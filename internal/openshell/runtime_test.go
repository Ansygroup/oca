// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package openshell

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"ansy/oca/internal/buildinfo"
	"ansy/oca/internal/sandboxpkg"
)

type recordingWriter struct {
	bytes.Buffer
}

func TestCurrentCompatibilityIsFixedRelease(t *testing.T) {
	oldVersion := buildinfo.Version
	buildinfo.Version = "missing"
	defer func() { buildinfo.Version = oldVersion }()

	compat, err := CurrentCompatibility()
	if err != nil {
		t.Fatalf("CurrentCompatibility() error = %v", err)
	}

	if compat.OpenShellVersion != Version {
		t.Fatalf("OpenShellVersion = %q", compat.OpenShellVersion)
	}
}

func TestPlatformForHost(t *testing.T) {
	platform, err := platformForHost()
	if supportedPlatform(runtime.GOOS + "-" + runtime.GOARCH) {
		if err != nil || platform != runtime.GOOS+"-"+runtime.GOARCH {
			t.Fatalf("platformForHost() = %q, %v", platform, err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected unsupported host error")
	}
}

func TestEnsureBinaryFailsClosedWithoutOperatorBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OCA_OPENSHELL_BIN", "")
	t.Setenv("NEMOCLAW_OPENSHELL_BIN", "")
	t.Setenv("PATH", t.TempDir())
	r := &Runtime{compat: Compatibility{OpenShellVersion: Version}, platform: "darwin-arm64"}
	_, err := r.EnsureBinary(context.Background())
	if err == nil || !strings.Contains(err.Error(), "OCA_OPENSHELL_BIN") || !strings.Contains(err.Error(), "does not download") {
		t.Fatalf("EnsureBinary() error = %v, want fail-closed guidance", err)
	}
}

func TestEnsureBinaryExplicitOverrideMustBeUsable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OCA_OPENSHELL_BIN", filepath.Join(t.TempDir(), "missing"))
	r := &Runtime{compat: Compatibility{OpenShellVersion: Version}, platform: "darwin-arm64"}
	if _, err := r.EnsureBinary(context.Background()); err == nil || !strings.Contains(err.Error(), "OCA_OPENSHELL_BIN") {
		t.Fatalf("EnsureBinary() error = %v, want explicit override error", err)
	}
}

func TestSupervisorImageFromEnv(t *testing.T) {
	t.Setenv("OCA_OPENSHELL_SUPERVISOR_IMAGE", "")
	if _, err := SupervisorImageFromEnv(); err == nil || !strings.Contains(err.Error(), "OCA_OPENSHELL_SUPERVISOR_IMAGE") {
		t.Fatalf("unset error = %v", err)
	}
	for _, bad := range []string{
		"ghcr.io/nvidia/openshell/supervisor@sha256:" + strings.Repeat("a", 64),
		"ghcr.io/example/supervisor:latest",
		"ghcr.io/example/supervisor@sha256:xyz",
	} {
		t.Setenv("OCA_OPENSHELL_SUPERVISOR_IMAGE", bad)
		if _, err := SupervisorImageFromEnv(); err == nil {
			t.Fatalf("SupervisorImageFromEnv(%q) succeeded, want error", bad)
		}
	}
	good := "ghcr.io/example/oca-supervisor@sha256:" + strings.Repeat("b", 64)
	t.Setenv("OCA_OPENSHELL_SUPERVISOR_IMAGE", good)
	if got, err := SupervisorImageFromEnv(); err != nil || got != good {
		t.Fatalf("SupervisorImageFromEnv() = %q, %v", got, err)
	}
}

func TestEnsureComponentCrossArchOverrideRecordsHash(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	supervisor := filepath.Join(dir, "openshell-sandbox")
	if err := os.WriteFile(supervisor, []byte("fake-linux-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OCA_OPENSHELL_SANDBOX_BIN", supervisor)
	r := &Runtime{compat: Compatibility{OpenShellVersion: Version}, platform: "darwin-arm64"}
	cacheDir := filepath.Join(dir, "cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path, err := r.ensureComponent(context.Background(), cacheDir, "openshell-sandbox", "OCA_OPENSHELL_SANDBOX_BIN", false)
	if err != nil {
		t.Fatalf("ensureComponent() error = %v", err)
	}
	if !cachedHashMatches(path) {
		t.Fatalf("cross-arch override hash was not recorded for %s", path)
	}
}
func TestEnsureBinaryReusesOperatorBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OCA_OPENSHELL_BIN", "")
	dir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "openshell"), []byte(versionedScript("printf cached")), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	path := filepath.Join(os.Getenv("HOME"), ".oca", "openshell", Version, "darwin-arm64", "openshell")

	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: "darwin-arm64",
	}

	got, err := r.EnsureBinary(context.Background())
	if err != nil {
		t.Fatalf("EnsureBinary() error = %v", err)
	}
	if got != path {
		t.Fatalf("path = %q, want %q", got, path)
	}
}

func TestEnsureBinaryPreservesCacheWhenVersionProbeTimesOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OCA_OPENSHELL_BIN", "")
	platform := "probe-timeout"
	dir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "openshell")
	contents := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then sleep 1; echo 'openshell 0.1.4'; fi\n"
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &Runtime{
		compat:              Compatibility{OpenShellVersion: Version},
		platform:            platform,
		versionProbeTimeout: 10 * time.Millisecond,
	}
	_, err := r.EnsureBinary(context.Background())
	if err == nil || !strings.Contains(err.Error(), "inconclusive") {
		t.Fatalf("EnsureBinary() error = %v, want inconclusive probe error", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("operator binary was removed after a timeout: %v", readErr)
	}
	if string(got) != contents {
		t.Fatalf("operator binary changed after a timeout")
	}
}

func TestCreateOwnedSandboxExplicitlyUsesDefaultWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OCA_OPENSHELL_BIN", "")
	argsPath := filepath.Join(t.TempDir(), "args")
	t.Setenv("ARGS_FILE", argsPath)

	platform := "test-default-workspace"
	cacheDir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binaryPath := filepath.Join(cacheDir, "openshell")
	script := versionedScript(`printf '%s\n' "$@" > "$ARGS_FILE"; printf '{"id":"object-1","name":"one","workspace":"default","phase":"Ready"}'`)
	if err := os.WriteFile(binaryPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: platform,
	}
	dockerDir := t.TempDir()
	docker := `#!/bin/sh
case "$1 $2" in
  "build --tag") echo "$3" > "$DOCKER_TAGS" ;;
  "image inspect")
    echo "$5" >> "$DOCKER_TAGS"
    printf '{"id":"%s","os":"linux","architecture":"arm64"}' "$IMAGE_ID" ;;
  *) exit 1 ;;
esac
`
	tagsPath := filepath.Join(dockerDir, "tags")
	imageID := "sha256:" + strings.Repeat("a", 64)
	t.Setenv("DOCKER_TAGS", tagsPath)
	t.Setenv("IMAGE_ID", imageID)
	if err := os.WriteFile(filepath.Join(dockerDir, "docker"), []byte(docker), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dockerDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	packagePath := t.TempDir()
	if err := os.WriteFile(filepath.Join(packagePath, "sandbox.env"), []byte("HOME=/sandbox\nOCA_SKILLS_DIR=/app/skills\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateSandboxOwnedAtGatewayWithEnv(t.Context(), "oca-owned", "https://127.0.0.1:18080", "default", "one", packagePath, nil, nil); err != nil {
		t.Fatal(err)
	}
	hash, err := sandboxpkg.DirectoryHash(packagePath)
	if err != nil {
		t.Fatal(err)
	}
	tag := "localhost/oca/agent:" + hash
	tags, err := os.ReadFile(tagsPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(tags)); !reflect.DeepEqual(got, []string{tag, tag}) {
		t.Fatalf("Docker build and inspect tags = %q, want both %q", got, tag)
	}
	data, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	wantPrefix := []string{"--gateway", "oca-owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "default", "sandbox", "create"}
	if len(args) < len(wantPrefix) || !reflect.DeepEqual(args[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("create args = %#v, want prefix %#v", args, wantPrefix)
	}
	if !strings.Contains(string(data), "--from\n"+imageID+"\n") {
		t.Fatalf("create args = %#v, want inspected image ID %q", args, imageID)
	}
	// A host process environment variable cannot protect the remote login shell.
	// HOME must be delivered through OpenShell's workload environment flag.
	if !strings.Contains(strings.Join(args, "\n"), "--env\nHOME=/sandbox\n") {
		t.Fatalf("create args = %#v, missing protected workload HOME", args)
	}
	if !strings.Contains(strings.Join(args, "\n"), "--env\nOCA_SKILLS_DIR=/app/skills\n") {
		t.Fatalf("create args = %#v, missing workload skills directory", args)
	}
}

func TestRunStreamsAndCapturesOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cacheDir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	binaryPath := filepath.Join(cacheDir, "openshell")
	if err := os.WriteFile(binaryPath, []byte(versionedScript("echo live-out\necho live-err >&2")), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: "darwin-arm64",
		stdout:   &stdout,
		stderr:   &stderr,
	}

	result, err := r.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if strings.TrimSpace(result.Stdout) != "live-out" {
		t.Fatalf("result stdout = %q", result.Stdout)
	}
	if strings.TrimSpace(result.Stderr) != "live-err" {
		t.Fatalf("result stderr = %q", result.Stderr)
	}
	if strings.TrimSpace(stdout.String()) != "live-out" {
		t.Fatalf("streamed stdout = %q", stdout.String())
	}
	if strings.TrimSpace(stderr.String()) != "live-err" {
		t.Fatalf("streamed stderr = %q", stderr.String())
	}
}

func TestRunDoesNotAttachStdinForNonInteractiveCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cacheDir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	binaryPath := filepath.Join(cacheDir, "openshell")
	script := versionedScript("if read line; then echo got:$line; else echo no-input; fi")
	if err := os.WriteFile(binaryPath, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	var stdout bytes.Buffer
	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: "darwin-arm64",
		stdout:   &stdout,
		stdin:    strings.NewReader("hello\n"),
	}

	result, err := r.Run(context.Background(), "sandbox", "create")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if strings.TrimSpace(result.Stdout) != "no-input" {
		t.Fatalf("result stdout = %q, want no-input", result.Stdout)
	}
}

func TestRunAttachesStdinForSandboxConnect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cacheDir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	binaryPath := filepath.Join(cacheDir, "openshell")
	script := versionedScript("if read line; then echo got:$line; else echo no-input; fi")
	if err := os.WriteFile(binaryPath, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	var stdout bytes.Buffer
	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: "darwin-arm64",
		stdout:   &stdout,
		stdin:    strings.NewReader("hello\n"),
	}

	result, err := r.Run(context.Background(), "sandbox", "connect", "sbx_123")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if strings.TrimSpace(result.Stdout) != "got:hello" {
		t.Fatalf("result stdout = %q, want got:hello", result.Stdout)
	}
}

func TestIsSandboxReadyUsesQuietStructuredGet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cacheDir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	binaryPath := filepath.Join(cacheDir, "openshell")
	script := versionedScript("printf '{\"id\":\"object-1\",\"name\":\"sbx_123\",\"phase\":\"Ready\"}\\n'\nprintf 'should-stay-hidden\\n' >&2")
	if err := os.WriteFile(binaryPath, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	var stdout recordingWriter
	var stderr recordingWriter
	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: "darwin-arm64",
		stdout:   &stdout,
		stderr:   &stderr,
	}

	ready, err := r.isSandboxReady(context.Background(), binaryPath, "sbx_123")
	if err != nil {
		t.Fatalf("isSandboxReady() error = %v", err)
	}
	if !ready {
		t.Fatalf("expected sandbox to be ready")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected quiet polling stdout, got %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected quiet polling stderr, got %q", stderr.String())
	}
}

func versionedScript(body string) string {
	return "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'openshell 0.1.4'; exit 0; fi\n" + body + "\n"
}

func TestDeletionPollingCapturesOutput(t *testing.T) {
	for _, message := range []string{"sandbox not found", "TLS certificate file not found"} {
		t.Run(message, func(t *testing.T) { checkDeletionPollingOutput(t, message) })
	}
}

func checkDeletionPollingOutput(t *testing.T, message string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := versionedScript("echo '" + message + "' >&2; exit 1")
	if err := os.WriteFile(filepath.Join(dir, "openshell"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	r := &Runtime{
		compat:   Compatibility{OpenShellVersion: Version},
		platform: "darwin-arm64",
		stdout:   &output, stderr: &output,
	}
	err := WaitSandboxDeletion(t.Context(), r, Result{Stdout: "deletion accepted; cleanup is pending"}, "one")
	if message == "sandbox not found" {
		if err != nil {
			t.Fatal(err)
		}
	} else if err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("unexpected failure lost its diagnostic: %v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("polling leaked output: %q", output.String())
	}
	// Quiet polling must not mutate the runtime's normal output writers.
	_, _ = r.Run(t.Context(), "sandbox", "get", "one")
	if !strings.Contains(output.String(), message) {
		t.Fatalf("normal command stopped streaming: %q", output.String())
	}
}

func TestSandboxEnvArgsReadsPackageEnvironment(t *testing.T) {
	dir := t.TempDir()
	if got := sandboxEnvArgs(dir); len(got) != 0 {
		t.Fatalf("missing sandbox.env args = %v, want none", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "sandbox.env"), []byte("# comment\nHOME=/sandbox\n\ninvalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(sandboxEnvArgs(dir), " ")
	if got != "--env HOME=/sandbox" {
		t.Fatalf("sandboxEnvArgs = %q", got)
	}
}
