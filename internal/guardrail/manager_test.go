// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guardrail

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestManagedServerStartStatusStop(t *testing.T) {
	t.Setenv("NVIDIA_API_KEY", "")
	installFakeDocker(t)
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	if err := m.Setup(context.Background(), "python3.12", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveKey(context.Background(), strings.NewReader("stored-secret-key\n")); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	cfg := DefaultConfig()
	cfg.Port = port
	cfg.CredentialSource = "file"
	if err := Save(m.configPath(), cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	started, err := m.Start(ctx)
	if err != nil || !started {
		t.Fatalf("start = %t, %v", started, err)
	}
	trace, err := os.ReadFile(os.Getenv("FAKE_DOCKER_TRACE"))
	if err != nil || strings.Contains(string(trace), "stored-secret-key") {
		t.Fatalf("Docker arguments exposed API key: %v", err)
	}
	if !strings.Contains(string(trace), "--user 10001:10001") {
		t.Fatalf("Docker did not use the policy owner's non-root UID/GID: %s", trace)
	}
	t.Cleanup(func() { _, _ = m.Stop(context.Background()) })
	assertManagedRunning(t, m, ctx, cfg.Port)
	started, err = m.Start(ctx)
	if err != nil || started {
		t.Fatalf("idempotent start = %t, %v", started, err)
	}
	stopped, err := m.Stop(ctx)
	if err != nil || !stopped {
		t.Fatalf("stop = %t, %v", stopped, err)
	}
	if _, err := m.Verify(ctx); err == nil {
		t.Fatal("expected verification to fail after stop")
	}
}

func TestFailedStartRetainsStoppedContainerForInspection(t *testing.T) {
	t.Setenv("NVIDIA_API_KEY", "test-key")
	t.Setenv("FAKE_GUARDRAIL_FAIL_CHECK", "1")
	statePath := installFakeDocker(t)
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	if err := m.Setup(context.Background(), "", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	cfg := DefaultConfig()
	cfg.Port = port
	if err := Save(m.configPath(), cfg); err != nil {
		t.Fatal(err)
	}
	started, err := m.Start(context.Background())
	if err == nil || started || !strings.Contains(err.Error(), "docker logs "+containerName) {
		t.Fatalf("start = %t, %v; expected failure with log instructions", started, err)
	}
	stateData, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Present bool `json:"present"`
		Running bool `json:"running"`
	}
	if err := json.Unmarshal(stateData, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Present || state.Running {
		t.Fatalf("failed container state = %+v; want present and stopped", state)
	}
}

func assertManagedRunning(t *testing.T, m Manager, ctx context.Context, port int) {
	t.Helper()
	status, err := m.Status(ctx)
	if err != nil || !status.Running || status.Container != containerName || !status.Installed {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if verified, err := m.Verify(ctx); err != nil || verified.Port != port {
		t.Fatalf("verify = %+v, %v", verified, err)
	}
}

func TestStopRefusesUnmanagedContainer(t *testing.T) {
	statePath := installFakeDocker(t)
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	data, err := json.Marshal(map[string]any{"present": true, "running": true, "name": containerName, "label": "other", "tag": imageName})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Stop(context.Background()); err == nil {
		t.Fatal("expected unmanaged container to be protected")
	}
}

func TestSetupInstallsBundledPolicyWithoutNetwork(t *testing.T) {
	installFakeDocker(t)
	m := Manager{Root: filepath.Join(t.TempDir(), "managed")}
	if err := m.Setup(context.Background(), "", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(m.configPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.policyPath(), ConfigID, "prompts.yml")); err != nil {
		t.Fatal(err)
	}
	dockerfile, err := os.ReadFile(filepath.Join(m.buildPath(), "Dockerfile"))
	if err != nil || !strings.Contains(string(dockerfile), "FROM python:3.12-slim") || !strings.Contains(string(dockerfile), Version) || !strings.Contains(string(dockerfile), "USER guardrails") {
		t.Fatalf("Dockerfile = %q, %v", dockerfile, err)
	}
}

func TestSetupRejectsOtherPythonVersions(t *testing.T) {
	if err := (Manager{}).Setup(context.Background(), "python3.11", io.Discard, io.Discard); err == nil {
		t.Fatal("expected host Python 3.11 selection to be rejected")
	}
}

func installFakeDocker(t *testing.T) string {
	t.Cleanup(SetCredentialStorageForTesting(false))
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake Docker server lifecycle uses Unix signals")
	}
	dir := t.TempDir()
	for _, target := range []struct{ name, source string }{
		{"docker", "./testdata/fakedocker"},
		{"server", "./testdata/fakeserver"},
	} {
		build := exec.Command("go", "build", "-o", filepath.Join(dir, target.name), target.source)
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v: %s", target.name, err, output)
		}
	}
	statePath := filepath.Join(dir, "state.json")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_STATE", statePath)
	t.Setenv("FAKE_DOCKER_TRACE", filepath.Join(dir, "trace.log"))
	t.Setenv("FAKE_GUARDRAIL_SERVER", filepath.Join(dir, "server"))
	t.Cleanup(SetDockerPathForTesting(filepath.Join(dir, "docker")))
	t.Cleanup(SetHostUserIDsForTesting(10001, 10001))
	return statePath
}

func TestStartRejectsRootHostUser(t *testing.T) {
	t.Cleanup(SetHostUserIDsForTesting(0, 0))
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	if err := Save(m.configPath(), DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if started, err := m.Start(context.Background()); started || err == nil || !strings.Contains(err.Error(), "non-root user") {
		t.Fatalf("start as root = %t, %v; want non-root user error", started, err)
	}
}

func TestConfigRejectsNVIDIAHostWithoutV1(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config: %v", err)
	}
	cfg.Endpoint = "https://integrate.api.nvidia.com"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected missing /v1 to be rejected")
	}
	cfg.Endpoint = "https://integrate.api.nvidia.com/v1"
	cfg.APIKeyEnv = "NOT-AN-ENV-NAME"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid environment variable name to be rejected")
	}
}

func TestSetupFilesAndSavedKeyStayPrivate(t *testing.T) {
	t.Cleanup(SetCredentialStorageForTesting(false))
	t.Setenv("NVIDIA_API_KEY", "")
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	if err := m.installPolicy(); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureDefaultConfig(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveKey(context.Background(), strings.NewReader("secret-key\n")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{m.configPath(), m.keyPath(), filepath.Join(m.policyPath(), ConfigID, "config.yml")} {
		assertMode(t, path, 0o600)
	}
	assertMode(t, m.Root, 0o700)
	fileConfig := DefaultConfig()
	fileConfig.CredentialSource = "file"
	if key, err := m.apiKey(context.Background(), fileConfig); err != nil || key != "secret-key" {
		t.Fatalf("stored key = %q, err = %v", key, err)
	}
	t.Setenv("NVIDIA_API_KEY", "environment-key")
	if key, err := m.apiKey(context.Background(), DefaultConfig()); err != nil || key != "environment-key" {
		t.Fatalf("environment key = %q, err = %v", key, err)
	}
	if key, err := m.apiKey(context.Background(), fileConfig); err != nil || key != "secret-key" {
		t.Fatalf("file credential source = %q, err = %v", key, err)
	}
	if _, err := m.SaveKey(context.Background(), strings.NewReader("\n")); err == nil {
		t.Fatal("expected empty key to be rejected")
	}
}

func assertMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != mode {
		t.Fatalf("path %s: info=%v err=%v, want mode=%o", path, info, err, mode)
	}
}

func TestSetupPreservesEditedPolicy(t *testing.T) {
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	if err := m.installPolicy(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.policyPath(), ConfigID, "prompts.yml")
	if err := os.WriteFile(path, []byte("edited policy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.installPolicy(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "edited policy" {
		t.Fatalf("edited policy was overwritten: %q, %v", data, err)
	}
}

func TestVerifyCheckUsesConfiguredModelAndPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/checks" {
			t.Errorf("path = %q", r.URL.Path)
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 2048))
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		if !strings.Contains(string(body), `"model":"safety-model"`) || !strings.Contains(string(body), `"config_id":"noca-input"`) {
			t.Errorf("unexpected request body: %s", body)
		}
		_, _ = w.Write([]byte(`{"status":"passed","content":"Hello"}`))
	}))
	defer server.Close()
	_, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Port, cfg.Model = port, "safety-model"
	if err := (Manager{}).verifyCheck(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
}
