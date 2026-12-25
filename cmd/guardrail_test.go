// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ansy/oca/internal/config"
	"ansy/oca/internal/guardrail"
	"ansy/oca/internal/router"
)

func TestGuardrailConfigureUpdatesRouterWithoutEnablingIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installFakeDockerForCommand(t)
	mgr := guardrailManager()
	configPath := filepath.Join(mgr.Root, "config.yaml")
	if err := guardrail.Save(configPath, guardrail.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	cmd := newGuardrailCommand()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.SetIn(strings.NewReader("private-key\n"))
	cmd.SetArgs([]string{"configure", "--model", "nvidia/nemotron-3-ultra-550b-a55b", "--endpoint", "https://integrate.api.nvidia.com/v1", "--api-key-stdin", "--timeout-seconds", "45"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "private-key") {
		t.Fatal("API key was printed")
	}
	cfg, err := guardrail.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "nvidia/nemotron-3-ultra-550b-a55b" || cfg.TimeoutSeconds != 45 || cfg.CredentialSource != "file" {
		t.Fatalf("saved config = %+v", cfg)
	}
	keyPath := filepath.Join(mgr.Root, "api-key")
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file = %v, err = %v", info, err)
	}
	routerCfg, err := router.LoadConfig(config.RouterConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if routerCfg.Guardrails.Enabled || routerCfg.Guardrails.Model != cfg.Model || routerCfg.Guardrails.TimeoutSeconds != 45 {
		t.Fatalf("router guardrails = %+v", routerCfg.Guardrails)
	}
}

func TestGuardrailConfigureRejectsNVIDIAEndpointWithoutV1(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installFakeDockerForCommand(t)
	mgr := guardrailManager()
	path := filepath.Join(mgr.Root, "config.yaml")
	if err := guardrail.Save(path, guardrail.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	cmd := newGuardrailCommand()
	cmd.SetArgs([]string{"configure", "--endpoint", "https://integrate.api.nvidia.com"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected missing /v1 to be rejected")
	}
	cfg, err := guardrail.Load(path)
	if err != nil || cfg.Endpoint != guardrail.DefaultEndpoint {
		t.Fatalf("configuration changed after invalid endpoint: %+v, %v", cfg, err)
	}
}

func TestGuardrailDisablePreservesSettingsAndEnableRequiresRunningService(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := config.RouterConfigPath()
	routerCfg, err := router.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	routerCfg.Guardrails = router.GuardrailsConfig{Enabled: true, URL: "http://127.0.0.1:8000", ConfigID: guardrail.ConfigID, Model: "safety-model", TimeoutSeconds: 5}
	if err := router.SaveConfig(path, routerCfg); err != nil {
		t.Fatal(err)
	}
	cmd := newGuardrailCommand()
	cmd.SetArgs([]string{"disable"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	updated, err := router.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Guardrails.Enabled || updated.Guardrails.URL != routerCfg.Guardrails.URL || updated.Guardrails.Model != routerCfg.Guardrails.Model {
		t.Fatalf("router guardrails after disable = %+v", updated.Guardrails)
	}
	cmd = newGuardrailCommand()
	cmd.SetArgs([]string{"enable"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected enable to reject a missing Guardrails service")
	}
	updated, err = router.LoadConfig(path)
	if err != nil || updated.Guardrails.Enabled {
		t.Fatalf("enable changed router without service: %+v, %v", updated.Guardrails, err)
	}
}

func TestGuardrailCommandsToggleRouterPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("NVIDIA_API_KEY", "test-key")
	installFakeDockerForCommand(t)
	mgr := guardrailManager()
	runGuardrailTestCommand(t, "setup")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	cfg := guardrail.DefaultConfig()
	cfg.Port = port
	if err := guardrail.Save(filepath.Join(mgr.Root, "config.yaml"), cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = mgr.Stop(context.Background()) })
	runGuardrailTestCommand(t, "start")
	assertRouterGuardrailEnabled(t, true)
	runGuardrailTestCommand(t, "disable")
	assertRouterGuardrailEnabled(t, false)
	runGuardrailTestCommand(t, "enable")
	assertRouterGuardrailEnabled(t, true)
	runGuardrailTestCommand(t, "stop")
	assertRouterGuardrailEnabled(t, true)
	runGuardrailTestCommand(t, "disable")
	assertRouterGuardrailEnabled(t, false)
}

func installFakeDockerForCommand(t *testing.T) {
	t.Cleanup(guardrail.SetCredentialStorageForTesting(false))
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake Docker server lifecycle uses Unix signals")
	}
	dir := t.TempDir()
	for _, target := range []struct{ name, source string }{
		{"docker", "../internal/guardrail/testdata/fakedocker"},
		{"server", "../internal/guardrail/testdata/fakeserver"},
	} {
		build := exec.Command("go", "build", "-o", filepath.Join(dir, target.name), target.source)
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v: %s", target.name, err, output)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_STATE", filepath.Join(dir, "state.json"))
	t.Setenv("FAKE_DOCKER_TRACE", filepath.Join(dir, "trace.log"))
	t.Setenv("FAKE_GUARDRAIL_SERVER", filepath.Join(dir, "server"))
	t.Cleanup(guardrail.SetDockerPathForTesting(filepath.Join(dir, "docker")))
	t.Cleanup(guardrail.SetHostUserIDsForTesting(10001, 10001))
}

func runGuardrailTestCommand(t *testing.T, name string) {
	t.Helper()
	command := newGuardrailCommand()
	command.SetOut(&bytes.Buffer{})
	command.SetArgs([]string{name})
	if err := command.Execute(); err != nil {
		t.Fatalf("guardrail %s: %v", name, err)
	}
}

func assertRouterGuardrailEnabled(t *testing.T, enabled bool) {
	t.Helper()
	cfg, err := router.LoadConfig(config.RouterConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Guardrails.Enabled != enabled {
		t.Fatalf("router input checks enabled = %t; want %t", cfg.Guardrails.Enabled, enabled)
	}
}
