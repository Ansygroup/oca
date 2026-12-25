// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// syntheticStatusKey is a fake provider key value. Status output must
// report only that the key is present, never the value itself.
const syntheticStatusKey = "synthetic-status-key-value-must-not-print"

// isolateStatusEnv points HOME at a fresh synthetic home and clears
// every env var status reads, so tests never see the real machine.
func isolateStatusEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OCA_CREDENTIAL_ROOT", "")
	t.Setenv("NOCA_CREDENTIAL_ROOT", "")
	t.Setenv("OCA_OPENSHELL_BIN", "")
	t.Setenv("NEMOCLAW_OPENSHELL_BIN", "")
	t.Setenv("OCA_OPENSHELL_SUPERVISOR_IMAGE", "")
	return home
}

func runStatus(t *testing.T, args ...string) string {
	t.Helper()
	oldOutput, oldCfgFile := output, cfgFile
	output, cfgFile = "text", ""
	t.Cleanup(func() {
		output, cfgFile = oldOutput, oldCfgFile
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})

	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs(args)
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("Execute(%v) error = %v (stderr: %s)", args, err, stderr.String())
	}
	return stdout.String()
}

func decodeStatus(t *testing.T, text string) statusReport {
	t.Helper()
	var report statusReport
	if err := json.Unmarshal([]byte(text), &report); err != nil {
		t.Fatalf("status JSON does not decode: %v\n%s", err, text)
	}
	return report
}

func writeStatusFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStatusEmptyHomeReportsNotConfigured(t *testing.T) {
	home := isolateStatusEnv(t)

	text := runStatus(t, "status")
	for _, want := range []string{
		"OCA status",
		filepath.Join(home, ".oca"),
		"missing",
		"OCA_OPENSHELL_BIN: not set",
		"OCA_OPENSHELL_SUPERVISOR_IMAGE: not set",
		"Providers: none configured",
		"Sandboxes: 0",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("status text missing %q:\n%s", want, text)
		}
	}

	report := decodeStatus(t, runStatus(t, "--output", "json", "status"))
	if report.Config.DirExists || report.Config.LegacyFallback ||
		report.Config.ConfigFilePresent || report.Config.RouterPresent || report.Config.SandboxesPresent {
		t.Fatalf("empty home config = %+v, want all absent", report.Config)
	}
	if report.OpenShell.BinaryEnvSet || report.OpenShell.SupervisorImageSet ||
		report.OpenShell.SupervisorImageValid || report.OpenShell.BinaryVersionProbed {
		t.Fatalf("empty home openshell = %+v, want unset and unprobed", report.OpenShell)
	}
	if report.OpenShell.RequiredVersion != "v0.1.4" {
		t.Fatalf("required OpenShell version = %q, want v0.1.4", report.OpenShell.RequiredVersion)
	}
	if len(report.Providers) != 0 || report.Sandboxes.Count != 0 || len(report.Errors) != 0 {
		t.Fatalf("empty home report = %+v, want no providers/sandboxes/errors", report)
	}
}

func TestStatusLegacyFallbackProvidersAndSandboxes(t *testing.T) {
	home := isolateStatusEnv(t)
	legacy := filepath.Join(home, ".noca")
	writeStatusFile(t, filepath.Join(legacy, "config.yaml"), "{}\n")
	writeStatusFile(t, filepath.Join(legacy, "router.yaml"), `
providers:
  main-openai:
    type: openai
    api_key_env: OCA_STATUS_TEST_KEY
  claude:
    type: anthropic
    api_key_env: OCA_STATUS_TEST_MISSING_KEY
  ollama:
    type: local
    base_url: http://127.0.0.1:11434
`)
	writeStatusFile(t, filepath.Join(legacy, "sandboxes.yaml"), `
sandboxes:
  - id: alpha
    state: ready
    active_task_id: task-1
  - id: beta
    state: stopped
`)
	t.Setenv("OCA_STATUS_TEST_KEY", syntheticStatusKey)
	t.Setenv("OCA_STATUS_TEST_MISSING_KEY", "")

	binary := filepath.Join(home, "openshell")
	writeStatusFile(t, binary, "synthetic, never executed by status\n")
	if err := os.Chmod(binary, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OCA_OPENSHELL_BIN", binary)
	t.Setenv("OCA_OPENSHELL_SUPERVISOR_IMAGE",
		"registry.example.invalid/oca/supervisor@sha256:"+strings.Repeat("a", 64))

	text := runStatus(t, "status")
	jsonText := runStatus(t, "--output", "json", "status")
	for _, out := range []string{text, jsonText} {
		if strings.Contains(out, syntheticStatusKey) {
			t.Fatalf("status output leaked the synthetic key value:\n%s", out)
		}
		if strings.Contains(out, binary) {
			t.Fatalf("status output leaked the OpenShell binary path:\n%s", out)
		}
		if strings.Contains(out, "registry.example.invalid") {
			t.Fatalf("status output leaked the supervisor image reference:\n%s", out)
		}
	}
	if !strings.Contains(text, "legacy ~/.noca fallback") ||
		!strings.Contains(text, "main-openai (openai): key present") ||
		!strings.Contains(text, "claude (anthropic): key missing") ||
		!strings.Contains(text, "active task: sandbox alpha, task task-1") {
		t.Fatalf("status text missing expected lines:\n%s", text)
	}

	report := decodeStatus(t, jsonText)
	if !report.Config.LegacyFallback || !report.Config.DirExists ||
		!report.Config.ConfigFilePresent || !report.Config.RouterPresent || !report.Config.SandboxesPresent {
		t.Fatalf("legacy config = %+v, want fallback with all files present", report.Config)
	}
	if !report.OpenShell.BinaryEnvSet || !report.OpenShell.BinaryAbsolutePath ||
		!report.OpenShell.BinaryExecutableFile || report.OpenShell.BinaryVersionProbed {
		t.Fatalf("openshell binary = %+v, want set/absolute/executable/unprobed", report.OpenShell)
	}
	if !report.OpenShell.SupervisorImageSet || !report.OpenShell.SupervisorImageValid {
		t.Fatalf("supervisor image = %+v, want set and valid", report.OpenShell)
	}
	byName := map[string]statusProvider{}
	for _, p := range report.Providers {
		byName[p.Name] = p
	}
	if p := byName["main-openai"]; p.Type != "openai" || p.KeySource != "env" || !p.KeyPresent {
		t.Fatalf("main-openai provider = %+v, want openai with key present", p)
	}
	if p := byName["claude"]; p.Type != "anthropic" || p.KeySource != "env" || p.KeyPresent {
		t.Fatalf("claude provider = %+v, want anthropic with key missing", p)
	}
	if p := byName["ollama"]; p.Type != "local" || p.KeySource != "none" || p.KeyPresent {
		t.Fatalf("ollama provider = %+v, want local with no key", p)
	}
	if report.Sandboxes.Count != 2 || report.Sandboxes.States["ready"] != 1 ||
		report.Sandboxes.States["stopped"] != 1 ||
		len(report.Sandboxes.ActiveTasks) != 1 ||
		report.Sandboxes.ActiveTasks[0].SandboxID != "alpha" ||
		report.Sandboxes.ActiveTasks[0].TaskID != "task-1" {
		t.Fatalf("sandboxes = %+v, want 2 with one active task", report.Sandboxes)
	}
}

func TestStatusInvalidOpenShellEnvIsReportedNotLeaked(t *testing.T) {
	isolateStatusEnv(t)
	t.Setenv("OCA_OPENSHELL_BIN", "relative/openshell")
	invalidImage := "ghcr.io/nvidia/openshell/supervisor@sha256:" + strings.Repeat("b", 64)
	t.Setenv("OCA_OPENSHELL_SUPERVISOR_IMAGE", invalidImage)

	text := runStatus(t, "status")
	jsonText := runStatus(t, "--output", "json", "status")
	for _, out := range []string{text, jsonText} {
		if strings.Contains(out, "relative/openshell") || strings.Contains(out, invalidImage) {
			t.Fatalf("status output leaked an env value:\n%s", out)
		}
	}
	if !strings.Contains(text, "OCA_OPENSHELL_BIN: set but not usable") ||
		!strings.Contains(text, "OCA_OPENSHELL_SUPERVISOR_IMAGE: set but invalid") {
		t.Fatalf("status text missing invalid lines:\n%s", text)
	}

	report := decodeStatus(t, jsonText)
	if !report.OpenShell.BinaryEnvSet || report.OpenShell.BinaryAbsolutePath || report.OpenShell.BinaryExecutableFile {
		t.Fatalf("binary = %+v, want set but not absolute/executable", report.OpenShell)
	}
	if !report.OpenShell.SupervisorImageSet || report.OpenShell.SupervisorImageValid {
		t.Fatalf("supervisor = %+v, want set but invalid", report.OpenShell)
	}
}

func TestStatusCorruptLocalFilesSurfaceAsErrors(t *testing.T) {
	home := isolateStatusEnv(t)
	writeStatusFile(t, filepath.Join(home, ".oca", "router.yaml"), "providers: [unclosed\n")
	writeStatusFile(t, filepath.Join(home, ".oca", "sandboxes.yaml"), "sandboxes: [unclosed\n")

	report := decodeStatus(t, runStatus(t, "--output", "json", "status"))
	if len(report.Errors) != 2 {
		t.Fatalf("errors = %v, want router and sandbox registry errors", report.Errors)
	}
	joined := strings.Join(report.Errors, "\n")
	if !strings.Contains(joined, "router config") || !strings.Contains(joined, "sandbox registry") {
		t.Fatalf("errors = %v, want both sources named", report.Errors)
	}
}

func TestStatusRejectsExtraArgs(t *testing.T) {
	isolateStatusEnv(t)
	oldOutput, oldCfgFile := output, cfgFile
	output, cfgFile = "text", ""
	t.Cleanup(func() {
		output, cfgFile = oldOutput, oldCfgFile
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})

	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"status", "extra"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("Execute(status extra) error = nil, want error")
	}
}
