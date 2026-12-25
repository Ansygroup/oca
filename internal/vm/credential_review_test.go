// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSecureInstallRejectsUnsupportedPackageBeforeStaging(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "old.tar.gz")
	if err := os.WriteFile(archive, mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh"}), 0o600); err != nil {
		t.Fatal(err)
	}
	installer := RemoteServiceInstaller{verifyPackage: fixtureServicePackageVerifier, LockServices: noOpServiceLock,
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		RunCommand: func(context.Context, sshClient, string) (string, error) {
			t.Fatal("unsupported package reached remote deployment")
			return "", nil
		},
		UploadArchive: func(context.Context, sshClient, string, string) error {
			t.Fatal("unsupported package uploaded")
			return nil
		},
	}
	err := installer.Install(context.Background(), InstallOptions{SecureCredentials: true, ServiceAuthToken: "token", ServiceTLS: testServiceTLSMaterial(), Connection: SSHConnectionInfo{Host: "test", Port: 22, Username: "test"}, Package: ServicePackageRef{Platform: linuxARM64ServicePlatform, Version: "1.0.0", LocalPath: archive}})
	if err == nil || !strings.Contains(err.Error(), "credential-contract.json") {
		t.Fatal("missing actionable package error", err)
	}
}

func TestSecureInstallTargetPreflightPrecedesStaging(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "secure.tar.gz")
	contract := `{"version":1,"token_format":"sha256-v1","runtime_tls":true}`
	if err := os.WriteFile(archive, mustTarGzArchiveBytes(t, map[string]string{"credential-contract.json": contract}), 0o600); err != nil {
		t.Fatal(err)
	}
	installer := RemoteServiceInstaller{RunCommand: func(_ context.Context, _ sshClient, command string) (string, error) {
		if !strings.Contains(command, "sudo -n true") || !strings.Contains(command, "systemctl show") {
			t.Fatal("unexpected mutation before capability check", command)
		}
		return "", errors.New("sudo unavailable")
	}}
	err := installer.preflightSecureInstall(context.Background(), &fakeSSHClient{}, InstallOptions{SecureCredentials: true, Package: ServicePackageRef{Platform: linuxARM64ServicePlatform, LocalPath: archive}})
	if err == nil || !strings.Contains(err.Error(), "passwordless sudo") {
		t.Fatal(err)
	}
}

func TestLifecycleUsesRemoteCredentialMode(t *testing.T) {
	for _, tt := range []struct {
		name, mode       string
		controllerSecure bool
		failure          error
		wantError        bool
	}{
		{"linux-controller-legacy", "", true, nil, false},
		{"mac-controller-secure", "secure", false, nil, false},
		{"incomplete", "", true, errors.New("partial secure stage"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			installer := RemoteServiceInstaller{RunCommand: func(_ context.Context, _ sshClient, command string) (string, error) {
				if !strings.Contains(command, "cmp -s") {
					t.Fatal("mode detection did not check installed unit")
				}
				return tt.mode, tt.failure
			}}
			_, err := installer.prepareLifecycleCredentials(context.Background(), &fakeSSHClient{}, ServiceLifecycleOptions{SecureCredentials: tt.controllerSecure, ServiceAuthToken: "token"}, linuxARM64ServicePlatform, "/opt/noca/services/1.0.0")
			if (err != nil) != tt.wantError {
				t.Fatal(err)
			}
		})
	}
}

func TestSecureReadinessUsesCanonicalRoutesOverTLS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux/POSIX readiness helper")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	stage := t.TempDir()
	// A user's curl defaults and proxy settings must not weaken or redirect the
	// private loopback probe, or cause curl to persist its authorization header.
	t.Setenv("CURL_HOME", stage)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	if err := os.WriteFile(filepath.Join(stage, ".curlrc"), []byte("proxy = http://127.0.0.1:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var certificate []byte
	for _, endpoint := range []struct {
		port  int
		route string
	}{{8000, "/health/ready"}, {8001, "/health"}, {8002, "/health"}} {
		server := serveCredentialReadyFixture(t, endpoint.port, endpoint.route, &calls)
		certificate = server.Certificate().Raw
	}
	directory := filepath.Join(stage, serviceTLSDirectoryName)
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate}), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := (RemoteServiceInstaller{local: true}).verifySecureLinuxServices(ctx, nil, stage, "readiness-test-token"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatal("not all services checked", calls.Load())
	}
	for _, token := range []string{"wrong-token", "injected\r\nX-Header: bad"} {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err := (RemoteServiceInstaller{local: true}).verifySecureLinuxServices(ctx, nil, stage, token)
		cancel()
		if err == nil {
			t.Fatal("readiness accepted an invalid credential")
		}
	}
	if err := os.WriteFile(filepath.Join(directory, "ca.pem"), []byte("not a trusted CA"), 0o600); err != nil {
		t.Fatal(err)
	}
	badTLS, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	if err := (RemoteServiceInstaller{local: true}).verifySecureLinuxServices(badTLS, nil, stage, "readiness-test-token"); err == nil {
		t.Fatal("readiness accepted an untrusted server")
	}
}

func serveCredentialReadyFixture(t *testing.T, port int, route string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Skipf("fixture port unavailable: %v", err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != route || r.Header.Get("Authorization") != "Bearer readiness-test-token" {
			http.Error(w, "wrong request", http.StatusNotFound)
			return
		}
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}
