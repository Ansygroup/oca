// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ansy/oca/internal/config"
	"ansy/oca/internal/credentials"
	"ansy/oca/internal/openshell"
)

func TestLiveGatewayCredentialRecovery(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("NOCA_CREDENTIAL_CONSUMERS_LIVE") != "1" {
		t.Skip("isolated Linux container and unlocked test collection required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	rt, err := openshell.ResolveRuntimeWithWriters(io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := rt.EnsureGatewayBinary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	root := config.OpenShellGatewayDir()
	v := Manifest{Name: "credential-live-recovery", Endpoint: "https://127.0.0.1:19871", TLSDir: filepath.Join(root, "tls"), JWTDir: filepath.Join(root, "jwt"), GatewayBinary: binary}
	m := Manager{RunCommand: runCommand}
	if err := m.generateCertificates(ctx, v); err != nil {
		t.Fatal(err)
	}
	original := map[string][]byte{}
	for _, path := range privateGatewayPaths(v) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		original[path] = raw
	}
	registerLiveCredentialGateway(t, ctx, rt, v)
	checkLiveCredentialGatewayRecovery(t, ctx, rt, v, original)
	checkLiveCredentialGatewayTLS(t, ctx, rt, v)
	checkLiveGatewayKeysAbsent(t, original)
	if err := RetireCredentials(ctx, v, credentials.Default()); err != nil {
		t.Fatal(err)
	}
	t.Log("PASS: pinned upstream certgen and CLI mTLS handshake, protected TLS/JWT keys, private registration copies on tmpfs, identity/registration restoration, no durable private keys, retirement")
}

func registerLiveCredentialGateway(t *testing.T, ctx context.Context, rt *openshell.Runtime, v Manifest) {
	t.Helper()
	discovery, err := RegistrationConfigDirectory(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RunWithEnv(ctx, map[string]string{"XDG_CONFIG_HOME": discovery, "OPENSHELL_LOCAL_TLS_DIR": v.TLSDir}, "gateway", "add", v.Endpoint, "--local", "--name", v.Name); err != nil {
		t.Fatal(err)
	}
	if err := PersistRegistration(ctx, v, credentials.Default()); err != nil {
		t.Fatal(err)
	}
	global, err := registrationUserPath(v)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(global); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("registration was not redirected to memory")
	}
}

func checkLiveCredentialGatewayRecovery(t *testing.T, ctx context.Context, rt *openshell.Runtime, v Manifest, original map[string][]byte) {
	t.Helper()
	if err := releaseSecureGateway(v); err != nil {
		t.Fatal(err)
	}
	for path := range original {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("runtime private key survived release")
		}
	}
	if err := prepareSecureGateway(ctx, v); err != nil {
		t.Fatal(err)
	}
	for path, previous := range original {
		actual, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(actual, previous) {
			t.Fatal("gateway identity changed across runtime recovery")
		}
	}
	result, err := rt.Run(ctx, "gateway", "list", "--output", "json")
	if err != nil || !strings.Contains(result.Stdout, v.Name) {
		t.Fatal("registration did not survive recovery", err)
	}
}

func checkLiveCredentialGatewayTLS(t *testing.T, ctx context.Context, rt *openshell.Runtime, v Manifest) {
	t.Helper()
	// Exercise the actual upstream client's loading of the restored registration.
	// This endpoint proves mutual TLS only; it is not a gateway RPC fixture.
	certificate, err := tls.LoadX509KeyPair(filepath.Join(v.TLSDir, "server", tlsCertificateFilename), filepath.Join(v.TLSDir, "server", tlsKeyFilename))
	if err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(filepath.Join(v.TLSDir, caCertificateFilename))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	listener, err := tls.Listen("tcp", "127.0.0.1:19871", &tls.Config{Certificates: []tls.Certificate{certificate}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	handshake := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			handshake <- err
			return
		}
		defer func() { _ = connection.Close() }()
		_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
		handshake <- connection.(*tls.Conn).Handshake()
	}()
	probe, cancelProbe := context.WithTimeout(ctx, 6*time.Second)
	probeResult, probeError := rt.Run(probe, "--gateway", v.Name, "--gateway-endpoint", v.Endpoint, "status", "--output", "json")
	cancelProbe()
	select {
	case err := <-handshake:
		if err != nil {
			t.Fatal("upstream client rejected restored mTLS material", err)
		}
	case <-time.After(time.Second):
		t.Log("synthetic endpoint client diagnostics:", probeError, probeResult.Stdout, probeResult.Stderr)
		t.Fatal("upstream CLI did not authenticate with restored client keys")
	}
}

func checkLiveGatewayKeysAbsent(t *testing.T, original map[string][]byte) {
	t.Helper()
	if err := filepath.WalkDir(credentials.DefaultRoot(), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, key := range original {
			if bytes.Contains(raw, key) {
				t.Error("private gateway key found on durable storage")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
