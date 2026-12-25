// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLocalPlatformMatrix(t *testing.T) {
	for _, tc := range []struct{ os, arch, want string }{
		{"darwin", "arm64", "macos-arm64"}, {"darwin", "amd64", "macos-x86_64"},
		{"linux", "arm64", "linux-arm64"}, {"linux", "amd64", "linux-x86_64"},
		{"windows", "amd64", "windows"}, {"windows", "arm64", "windows"},
	} {
		got, err := servicePlatformForHost(tc.os, tc.arch)
		if err != nil || got != tc.want {
			t.Fatalf("%s/%s = %q, %v", tc.os, tc.arch, got, err)
		}
	}
	if _, err := servicePlatformForHost("linux", "386"); err == nil {
		t.Fatal("unsupported architecture accepted")
	}
	got, err := (SSHPlatformDetector{}).Detect(context.Background(), SSHConnectionInfo{Local: true, Host: "not-an-ssh-host"})
	want, _ := localServicePlatform()
	if err != nil || got != want {
		t.Fatalf("local detection = %q, %v", got, err)
	}
}

func TestLocalAddUsesSharedDownloadCacheAndLifecycle(t *testing.T) {
	for _, platform := range []string{"macos-arm64", "macos-x86_64", "linux-arm64", "linux-x86_64", "windows"} {
		t.Run(platform, func(t *testing.T) {
			requests := 0
			packages := localTestPackages(t, platform, &requests)
			// Fresh registries exercise cold and warm installs against the same cache.
			for pass := 0; pass < 2; pass++ {
				checkLocalRegistration(t, platform, packages)
				if requests != 2 {
					t.Fatalf("pass %d HTTP requests = %d, want 2 total", pass, requests)
				}
			}
		})
	}
}

func localTestPackages(t *testing.T, platform string, requests *int) ServicePackageManager {
	t.Helper()
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	if platform == "windows" {
		archive = mustZipArchiveBytes(t, map[string]string{"run_executables.ps1": "# launcher"})
	}
	name, err := serviceArchiveFileName(platform, "0.0.60")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		*requests++
		if req.URL.Path == "/releases/tags/services-v0.0.60" {
			return jsonValueResponse(t, req, http.StatusOK, githubRelease{
				TagName: "services-v0.0.60",
				Assets:  []githubReleaseAsset{githubAsset(name, "https://example.invalid/"+name, sha256Digest(archive))},
			}), nil
		}
		if req.URL.Path != "/"+name || req.Header.Get("Authorization") != "" {
			t.Errorf("unexpected archive request %s", req.URL)
		}
		return byteResponse(req, http.StatusOK, archive), nil
	})}
	return ServicePackageManager{CacheDir: t.TempDir(), ReleaseAPIURL: "https://example.invalid/releases", HTTPClient: signedTestServiceClient(t, client)}
}

func checkLocalRegistration(t *testing.T, platform string, packages ServicePackageManager) {
	t.Helper()
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	detector := &fakePlatformDetector{platform: platform}
	installer := &fakeServiceInstaller{}
	controller := &fakeServiceLifecycleController{}
	manager := &Manager{Store: store, PlatformDetector: detector, ServicePackages: packages, ServiceInstaller: installer, ServiceController: controller}
	var progress []string
	record, err := manager.Add(context.Background(), AddOptions{Kind: KindLocal, DisplayName: "local", Address: "127.0.0.1", NOCAServicesVersion: "0.0.60", Progress: func(s string) { progress = append(progress, s) }})
	if err != nil {
		t.Fatal(err)
	}
	assertLocalRecord(t, record)
	if !detector.lastConnection.Local || !installer.lastConnection.Local || installer.lastServiceTLS == nil {
		t.Fatal("local transport or TLS missing")
	}
	if strings.Contains(strings.Join(progress, "\n"), macOSPermissionsNotice) != isMacOSServicePlatform(platform) {
		t.Fatal("incorrect permission notice")
	}
	assertLocalLifecycle(t, manager, controller, record)
	if _, err := manager.Add(context.Background(), AddOptions{Kind: KindLocal, DisplayName: "second"}); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate local: %v", err)
	}
	if installer.calls != 1 {
		t.Fatal("duplicate registration installed services")
	}
}

func assertLocalRecord(t *testing.T, record Record) {
	t.Helper()
	if record.Kind != KindLocal || record.Password != "" || record.Port != 0 {
		t.Fatal("invalid local record")
	}
	if record.ServiceAuthToken == "" || record.NOCAServicesVersion != "0.0.60" {
		t.Fatal("local registration lost credentials or package version")
	}
}

func assertLocalLifecycle(t *testing.T, manager *Manager, controller *fakeServiceLifecycleController, record Record) {
	t.Helper()
	for _, operation := range []func(context.Context, string) (ServiceLifecycleStatus, error){manager.ServicesStatus, manager.ServicesStart, manager.ServicesStop, manager.ServicesRestart} {
		if _, err := operation(context.Background(), "local"); err != nil {
			t.Fatal(err)
		}
		if !controller.lastOptions.Connection.Local {
			t.Fatal("lifecycle lost local transport")
		}
	}
	after, err := manager.Store.Get("local")
	if err != nil || after.ServiceAuthToken != record.ServiceAuthToken {
		t.Fatal("lifecycle changed credentials")
	}
}

func TestLocalTransportAndLock(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("live native Mac lock test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	installer := (RemoteServiceInstaller{}).withLocalTransport()
	client, err := installer.connect(ctx, SSHConnectionInfo{Local: true, Host: "invalid"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	target := filepath.Join(t.TempDir(), "directory with spaces", "secret")
	if err := installer.UploadText(ctx, client, target, "test-content", 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "test-content" {
		t.Fatal("local upload failed")
	}
	locked, release, err := installer.lockServices(ctx, client, "macos-arm64")
	if err != nil {
		t.Fatal(err)
	}
	out, err := locked.RunCommand(ctx, client, "printf 'direct-local-lock'")
	if err != nil || out != "direct-local-lock" {
		release()
		t.Fatalf("locked command = %q, %v", out, err)
	}
	if _, otherRelease, err := installer.lockServices(ctx, client, "macos-arm64"); err == nil {
		otherRelease()
		release()
		t.Fatal("concurrent lock accepted")
	}
	release()
	_, release, err = installer.lockServices(ctx, client, "macos-arm64")
	if err != nil {
		t.Fatal(err)
	}
	release()
}
