// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxpkg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestEmbeddedFilesRejectsObsoleteRuntime(t *testing.T) {
	for _, runtime := range []string{"legacy", "unknown"} {
		if _, err := EmbeddedFiles(PackageConfig{AgentRuntime: runtime}); err == nil || !strings.Contains(err.Error(), "recreate") {
			t.Fatalf("runtime %q: %v", runtime, err)
		}
	}
}

func TestEnsureExtractedWritesEmbeddedPackage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	manager := NewManager()
	pkg, err := manager.EnsureExtracted(PackageConfig{})
	if err != nil {
		t.Fatalf("EnsureExtracted() error = %v", err)
	}

	if pkg.Name != "noca-ubuntu-24.04" {
		t.Fatalf("pkg.Name = %q", pkg.Name)
	}

	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	for name := range files {
		if _, err := os.Stat(filepath.Join(pkg.Path, name)); err != nil {
			t.Fatalf("expected %s to exist: %v", name, err)
		}
	}
}

func TestRegistryWithoutCredentialsUsesExistingDockerCredentials(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "")
	t.Setenv(RegistryTokenEnv, "")
	var got []string
	manager := &Manager{CommandRunner: func(_ context.Context, env map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
		if len(env) != 0 {
			t.Errorf("Docker config unexpectedly replaced: %v", env)
		}
		got = append([]string(nil), args...)
		return nil, nil, nil
	}}
	session, err := manager.PrepareRegistryForImage(t.Context(), "ghcr.io/team/agent:v1", PullPolicyAlways)
	if err != nil {
		t.Fatal(err)
	}
	if session.DockerConfigDir != "" || strings.Join(got, " ") != "pull ghcr.io/team/agent:v1" {
		t.Fatalf("session=%v,args=%v", session, got)
	}
}

func TestPackageRuntimeChoosesCorrectConfiguration(t *testing.T) {
	for _, runtime := range []string{RuntimeNative, RuntimeCodex} {
		testPackageRuntimeConfiguration(t, runtime)
	}
}

func TestCodexCustomImageKeepsRuntimeConfiguration(t *testing.T) {
	files, err := EmbeddedFiles(PackageConfig{AgentRuntime: RuntimeCodex, BaseImage: "ghcr.io/example/test-codex@sha256:abc"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ghcr.io/example/test-codex@sha256:abc", "mkdir -p /app/.codex-home", "chown -R sandbox:sandbox /app/.codex-home", "ENV NOCA_AGENT_STATE_DIR=/app/.noca_runs"} {
		if !strings.Contains(files["Dockerfile"], want) {
			t.Fatalf("Dockerfile missing %q", want)
		}
	}
	for _, want := range []string{`approval_policy = "never"`, `wire_api = "responses"`, `model_provider = "noca_proxy"`} {
		if !strings.Contains(files[".codex/config.toml"], want) {
			t.Fatalf("Codex config missing %q", want)
		}
	}
	for _, stale := range []string{"profile =", "base_url =", "model ="} {
		if strings.Contains(files[".codex/config.toml"], stale) {
			t.Fatalf("Codex config overrides main configuration: %s", stale)
		}
	}
}

func testPackageRuntimeConfiguration(t *testing.T, runtime string) {
	t.Helper()
	files, err := EmbeddedFiles(PackageConfig{AgentRuntime: runtime})
	if err != nil {
		t.Fatal(err)
	}
	if runtime == RuntimeCodex {
		asset, err := embeddedAssets.ReadFile("assets/config.toml")
		if err != nil || strings.TrimSpace(files["config.toml"]) != strings.TrimSpace(string(asset)) {
			t.Fatalf("Codex harness configuration differs from asset: %v", err)
		}
	}
	if strings.Contains(files["config.toml"], "[services]") != (runtime == RuntimeNative || runtime == RuntimeCodex) {
		t.Fatalf("wrong config for %s", runtime)
	}
	if strings.Contains(files["Dockerfile"], "RUN python3 /tmp/prepare_native_skills.py") != (runtime == RuntimeNative) {
		t.Fatalf("wrong skills directory preparation for %s", runtime)
	}
	if strings.Contains(files["Dockerfile"], "noca_agent list --help") != (runtime == RuntimeNative) {
		t.Fatalf("wrong compatibility check for %s", runtime)
	}
	registryInit := strings.Index(files["Dockerfile"], "printf 'servers: {}\\n'")
	if (registryInit >= 0) != (runtime == RuntimeNative) {
		t.Fatalf("wrong MCP registry initialization for %s", runtime)
	}
	if runtime == RuntimeNative && registryInit > strings.Index(files["Dockerfile"], "config --check") {
		t.Fatal("MCP registry must exist before the native configuration check")
	}
}

func TestExplicitCodexDigestRetainsProviderConfiguration(t *testing.T) {
	const image = CodexSandboxImageRepo + "@sha256:57c657a372d39b8a456b0b92140f3e1b7a9c272a1103132479f5bc24615b717f"
	files, err := EmbeddedFiles(PackageConfig{AgentRuntime: RuntimeCodex, BaseImage: image})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files["config.toml"], "http://host.openshell.internal:8090/v1") || !strings.Contains(files["config.toml"], `api_key = "dummy"`) {
		t.Fatal("explicit Codex image lost its inference configuration")
	}
	if !strings.Contains(files["config.toml"], "[models.default]") || !strings.Contains(files["Dockerfile"], "mkdir -p /app/.codex-home") {
		t.Fatal("Codex needs the shared model/service config and a writable home")
	}
	if !strings.Contains(files["Dockerfile"], "RUN python3 /tmp/prepare_codex_runtime.py") || !strings.Contains(files["Dockerfile"], "--help | grep -q -- --state-dir") {
		t.Fatal("Codex needs the OpenShell signal adapter and shared-store compatibility check")
	}
	if strings.Contains(files["Dockerfile"], "noca_agent list --help") {
		t.Fatal("explicit Codex image was treated as native")
	}
}

func TestEnsureExtractedHashMatchesDirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	manager := NewManager()
	pkg, err := manager.EnsureExtracted(PackageConfig{})
	if err != nil {
		t.Fatalf("EnsureExtracted() error = %v", err)
	}

	gotHash, err := DirectoryHash(pkg.Path)
	if err != nil {
		t.Fatalf("DirectoryHash() error = %v", err)
	}

	if gotHash != pkg.Hash {
		t.Fatalf("directory hash = %q, want %q", gotHash, pkg.Hash)
	}
}

func TestEmbeddedFilesIncludeRuntimeEnv(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{
		SandboxName: "sbx_123",
	})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	runtimeEnv, ok := files["runtime.env"]
	if !ok {
		t.Fatal("runtime.env was not generated")
	}
	if !strings.Contains(runtimeEnv, `export OPENSHELL=true`) {
		t.Fatal("native launches must receive OPENSHELL through runtime.env")
	}
	if runtimeEnv == "" {
		t.Fatal("runtime.env was empty")
	}
	if !strings.Contains(runtimeEnv, `export PYTHONPATH="/app:${PYTHONPATH:-}"`) {
		t.Fatalf("runtime.env should prioritize the linked /app config package: %q", runtimeEnv)
	}
	if strings.Contains(runtimeEnv, "SANDBOX_NAME") {
		t.Fatalf("runtime.env should not include sandbox-specific values: %q", runtimeEnv)
	}
	if strings.Contains(runtimeEnv, "NOCA_PROVIDER_API_KEY") {
		t.Fatalf("runtime.env should not include Codex provider key by default: %q", runtimeEnv)
	}
	if !strings.Contains(runtimeEnv, `export all_proxy="$ALL_PROXY"`) {
		t.Fatalf("runtime.env should normalize proxy env casing: %q", runtimeEnv)
	}
}

func TestEmbeddedFilesIncludeConfigToml(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	if _, ok := files["config.toml"]; !ok {
		t.Fatal("expected config.toml to be included in embedded files")
	}
	if strings.TrimSpace(files["codex_config.toml"]) != "" {
		t.Fatalf("default package should leave codex_config.toml empty: %q", files["codex_config.toml"])
	}
	if _, ok := files[".codex/config.toml"]; ok {
		t.Fatal("default package should not include .codex/config.toml")
	}
}

func TestEmbeddedPolicyAllowsBroadFilesystemAndScopedNetworkBinaryAccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	policy := files["policy.yaml"]
	for _, want := range []string{
		"read_only:\n    - /\n",
		"read_write:\n    - /tmp\n",
		"- path: /usr/local/bin/codex*",
		"- path: /usr/local/lib/node_modules/@openai/codex/bin/codex.js",
		"- path: /usr/local/bin/python*",
		"- path: /usr/bin/curl",
		"host: github.com\n        port: 443",
		"host: release-assets.githubusercontent.com\n        port: 443",
	} {
		if !strings.Contains(policy, want) {
			t.Fatalf("policy.yaml missing %q:\n%s", want, policy)
		}
	}
	if strings.Contains(policy, `- path: "*"`) {
		t.Fatalf("policy.yaml should not allow all binaries for network access:\n%s", policy)
	}
}

func TestEmbeddedPolicyOmitsDefaultLocalMCP(t *testing.T) {
	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	var policy struct {
		NetworkPolicies map[string]any `yaml:"network_policies"`
	}
	if err := yaml.Unmarshal([]byte(files["policy.yaml"]), &policy); err != nil {
		t.Fatalf("decode policy.yaml: %v", err)
	}
	if _, ok := policy.NetworkPolicies["allow_local_mcp"]; ok {
		t.Fatalf("policy.yaml should omit allow_local_mcp:\n%s", files["policy.yaml"])
	}
}

func TestEmbeddedDockerfileUsesDefaultBaseImage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	dockerfile := files["Dockerfile"]
	if !strings.Contains(dockerfile, "ENV OPENSHELL=true") {
		t.Fatal("OpenShell sandbox image must enable agent compatibility mode")
	}
	if !strings.Contains(dockerfile, "ARG BASE_IMAGE="+DefaultSandboxBaseImage) {
		t.Fatalf("Dockerfile missing default base image %q:\n%s", DefaultSandboxBaseImage, dockerfile)
	}
}

func TestEmbeddedDockerfileUsesCodexBaseImageWhenConfigured(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{BaseImage: CodexSandboxBaseImage})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	dockerfile := files["Dockerfile"]
	if !strings.Contains(dockerfile, "ARG BASE_IMAGE="+CodexSandboxBaseImage) {
		t.Fatalf("Dockerfile missing Codex base image %q:\n%s", CodexSandboxBaseImage, dockerfile)
	}
	if strings.Contains(dockerfile, "ARG BASE_IMAGE="+DefaultSandboxBaseImage) {
		t.Fatalf("Dockerfile should not keep default base image:\n%s", dockerfile)
	}
}

func TestEmbeddedDockerfileUsesAWSBaseImageWhenConfigured(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{BaseImage: AWSSandboxBaseImage})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	dockerfile := files["Dockerfile"]
	if !strings.Contains(dockerfile, "ARG BASE_IMAGE="+AWSSandboxBaseImage) {
		t.Fatalf("Dockerfile missing AWS base image %q:\n%s", AWSSandboxBaseImage, dockerfile)
	}
	if strings.Contains(dockerfile, "ARG BASE_IMAGE="+DefaultSandboxBaseImage) {
		t.Fatalf("Dockerfile should not keep default base image:\n%s", dockerfile)
	}
}

func TestEmbeddedFilesIncludeCodexConfigWhenConfigured(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{BaseImage: CodexSandboxBaseImage})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	codexConfig := files[".codex/config.toml"]
	for _, want := range []string{
		`env_key = "NOCA_PROVIDER_API_KEY"`,
		`sandbox_mode = "danger-full-access"`,
		`model_context_window = 200000`,
	} {
		if !strings.Contains(codexConfig, want) {
			t.Fatalf(".codex/config.toml missing %q:\n%s", want, codexConfig)
		}
	}
	if files["codex_config.toml"] != codexConfig {
		t.Fatal("codex_config.toml and .codex/config.toml should match")
	}
}

func TestCodexProviderKeyComesFromMainConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{BaseImage: CodexSandboxBaseImage})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	runtimeEnv := files["runtime.env"]
	if strings.Contains(runtimeEnv, `NOCA_PROVIDER_API_KEY`) {
		t.Fatalf("runtime.env must not override main-config credentials:\n%s", runtimeEnv)
	}
}

func TestEmbeddedConfigDefaultsParserThroughRouter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	configToml := files["config.toml"]
	for _, want := range []string{
		"[parser]",
		"enabled = false",
		`model = "noca/parser"`,
		`base_url = "http://host.openshell.internal:8090/v1/completions"`,
		`api_key = "dummy"`,
	} {
		if !strings.Contains(configToml, want) {
			t.Fatalf("config.toml missing %q:\n%s", want, configToml)
		}
	}
}

func TestPrepareRegistryLogsInWithConfiguredCredentials(t *testing.T) {
	fixture := newRegistryRefreshFixture(t)
	session, err := fixture.manager.PrepareRegistryForImage(context.Background(), DefaultSandboxBaseImage, "")
	if err != nil {
		t.Fatalf("PrepareRegistryForImage() error = %v", err)
	}
	defer func() { _ = session.Cleanup() }()
	assertRegistryRefreshSession(t, fixture, session)
	assertRegistryRefreshCalls(t, fixture, session)
	assertRegistryRefreshOutput(t, fixture.stdout.String())
}

type registryRefreshFixture struct {
	manager  *Manager
	tempRoot string
	calls    *[]dockerCall
	stdout   *bytes.Buffer
}

func newRegistryRefreshFixture(t *testing.T) registryRefreshFixture {
	t.Helper()
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")

	tempRoot := t.TempDir()
	var calls []dockerCall
	var stdout bytes.Buffer
	recorder := &registryRefreshCommandRecorder{t: t, calls: &calls}
	manager := &Manager{
		TempDir: func(dir, pattern string) (string, error) {
			if dir != "" {
				t.Fatalf("temp dir parent = %q, want empty", dir)
			}
			return os.MkdirTemp(tempRoot, pattern)
		},
		CommandRunner: recorder.run,
		Stdout:        &stdout,
	}
	return registryRefreshFixture{manager: manager, tempRoot: tempRoot, calls: &calls, stdout: &stdout}
}

type registryRefreshCommandRecorder struct {
	t     *testing.T
	calls *[]dockerCall
}

func (r registryRefreshCommandRecorder) run(_ context.Context, env map[string]string, stdin io.Reader, output io.Writer, args ...string) ([]byte, []byte, error) {
	var body []byte
	if stdin != nil {
		body, _ = io.ReadAll(stdin)
	}
	call := dockerCall{Env: cloneMap(env), Stdin: string(body), Args: append([]string(nil), args...)}
	if len(args) > 1 && args[0] == "image" && args[1] == "inspect" {
		call.Stdin = ""
		*r.calls = append(*r.calls, call)
		return nil, []byte("missing"), errors.New("exit status 1")
	}
	if len(args) > 0 && args[0] == "pull" && output == nil {
		r.t.Fatal("docker pull output writer was nil")
	}
	if len(args) > 0 && args[0] == "login" && output != nil {
		r.t.Fatal("docker login should not stream output")
	}
	*r.calls = append(*r.calls, call)
	if output != nil {
		_, _ = io.WriteString(output, "pull progress\n")
	}
	return nil, nil, nil
}

func assertRegistryRefreshSession(t *testing.T, fixture registryRefreshFixture, session RegistrySession) {
	t.Helper()
	if session.DockerConfigDir == "" || !strings.HasPrefix(session.DockerConfigDir, fixture.tempRoot) {
		t.Fatalf("DockerConfigDir = %q, want under %q", session.DockerConfigDir, fixture.tempRoot)
	}
}

func assertRegistryRefreshCalls(t *testing.T, fixture registryRefreshFixture, session RegistrySession) {
	t.Helper()
	wantCalls := []dockerCall{
		{
			Env:   map[string]string{dockerConfigEnvVariable: session.DockerConfigDir},
			Stdin: "registry-secret",
			Args:  []string{"login", DefaultImageRegistry, "-u", "ci-bot", "--password-stdin"},
		},
		{
			Env:  map[string]string{dockerConfigEnvVariable: session.DockerConfigDir},
			Args: []string{"pull", DefaultSandboxBaseImage},
		},
	}
	if !reflect.DeepEqual(*fixture.calls, wantCalls) {
		t.Fatalf("docker calls = %#v, want %#v", *fixture.calls, wantCalls)
	}
	if got := session.Env()[dockerConfigEnvVariable]; got != session.DockerConfigDir {
		t.Fatalf("session env DOCKER_CONFIG = %q, want %q", got, session.DockerConfigDir)
	}
}

func assertRegistryRefreshOutput(t *testing.T, output string) {
	t.Helper()
	for _, want := range []string{
		"sandbox image pull policy is always",
		"refreshing sandbox base image from the registry",
		"logging Docker into ghcr.io as ci-bot",
		"pulling sandbox base image",
		"pull progress",
		"sandbox base image is available locally",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("stdout missing %q:\n%s", want, output)
		}
	}
}

func TestPrepareRegistryForImagePullsRequestedImage(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")

	var calls []dockerCall
	manager := &Manager{
		TempDir: os.MkdirTemp,
		CommandRunner: func(_ context.Context, env map[string]string, stdin io.Reader, output io.Writer, args ...string) ([]byte, []byte, error) {
			if len(args) > 1 && args[0] == "image" && args[1] == "inspect" {
				calls = append(calls, dockerCall{Env: cloneMap(env), Args: append([]string(nil), args...)})
				return nil, []byte("Error response from daemon: No such image: " + AgentImageForTag("v0.0.1")), errors.New("exit status 1")
			}
			var body []byte
			if stdin != nil {
				body, _ = io.ReadAll(stdin)
			}
			calls = append(calls, dockerCall{
				Env:   cloneMap(env),
				Stdin: string(body),
				Args:  append([]string(nil), args...),
			})
			return nil, nil, nil
		},
	}

	session, err := manager.PrepareRegistryForImage(context.Background(), AgentImageForTag("v0.0.1"), "")
	if err != nil {
		t.Fatalf("PrepareRegistryForImage() error = %v", err)
	}
	defer func() { _ = session.Cleanup() }()

	wantCalls := []dockerCall{
		{Args: []string{"image", "inspect", AgentImageForTag("v0.0.1")}},
		{
			Env:   map[string]string{dockerConfigEnvVariable: session.DockerConfigDir},
			Stdin: "registry-secret",
			Args:  []string{"login", DefaultImageRegistry, "-u", "ci-bot", "--password-stdin"},
		},
		{
			Env:  map[string]string{dockerConfigEnvVariable: session.DockerConfigDir},
			Args: []string{"pull", AgentImageForTag("v0.0.1")},
		},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("docker calls = %#v, want %#v", calls, wantCalls)
	}
}

func TestPrepareRegistryMissingPolicySkipsPullWhenImageExistsLocally(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")

	var stdout bytes.Buffer
	var calls []dockerCall
	manager := &Manager{
		CommandRunner: func(_ context.Context, env map[string]string, stdin io.Reader, output io.Writer, args ...string) ([]byte, []byte, error) {
			if stdin != nil {
				t.Fatal("stdin should be nil for local image inspect")
			}
			if output != nil {
				t.Fatal("output should be nil for local image inspect")
			}
			calls = append(calls, dockerCall{Env: cloneMap(env), Args: append([]string(nil), args...)})
			return []byte("image exists"), nil, nil
		},
		Stdout: &stdout,
	}

	session, err := manager.PrepareRegistryForImage(context.Background(), DefaultSandboxBaseImage, PullPolicyMissing)
	if err != nil {
		t.Fatalf("PrepareRegistryForImage() error = %v", err)
	}
	if session.DockerConfigDir != "" {
		t.Fatalf("DockerConfigDir = %q, want empty session", session.DockerConfigDir)
	}
	session, err = manager.PrepareRegistryForImage(context.Background(), CodexSandboxBaseImage, "")
	if err != nil || session.DockerConfigDir != "" {
		t.Fatalf("local Codex image: session=%+v, err=%v", session, err)
	}
	wantCalls := []dockerCall{
		{Args: []string{"image", "inspect", DefaultSandboxBaseImage}},
		{Args: []string{"image", "inspect", CodexSandboxBaseImage}},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("docker calls = %#v, want %#v", calls, wantCalls)
	}
	output := stdout.String()
	if !strings.Contains(output, "sandbox base image already exists locally") {
		t.Fatalf("stdout missing local-hit progress:\n%s", output)
	}
	if strings.Contains(output, "logging Docker into") || strings.Contains(output, "pulling sandbox base image") {
		t.Fatalf("stdout included auth/pull progress on local hit:\n%s", output)
	}
}

func TestDefaultPullPolicy(t *testing.T) {
	tests := map[string]PullPolicy{
		CodexSandboxBaseImage:                        PullPolicyNever,
		"other-agent:local":                          PullPolicyMissing,
		"registry.example/agent":                     PullPolicyAlways,
		"registry.example/agent:latest":              PullPolicyAlways,
		"registry.example/agent:LATEST":              PullPolicyAlways,
		"registry.example:5005/team/agent:v1.2.3":    PullPolicyMissing,
		"registry.example/agent@sha256:0123456789ab": PullPolicyMissing,
	}
	for image, want := range tests {
		if got := DefaultPullPolicy(image); got != want {
			t.Errorf("DefaultPullPolicy(%q) = %q, want %q", image, got, want)
		}
	}
}

func TestParsePullPolicy(t *testing.T) {
	for input, want := range map[string]PullPolicy{
		"":         "",
		" ALWAYS ": PullPolicyAlways,
		"missing":  PullPolicyMissing,
		"never":    PullPolicyNever,
	} {
		got, err := ParsePullPolicy(input)
		if err != nil {
			t.Fatalf("ParsePullPolicy(%q) error = %v", input, err)
		}
		if got != want {
			t.Errorf("ParsePullPolicy(%q) = %q, want %q", input, got, want)
		}
	}
	if _, err := ParsePullPolicy("sometimes"); err == nil || !strings.Contains(err.Error(), "always, missing, or never") {
		t.Fatalf("ParsePullPolicy(invalid) error = %v", err)
	}
}

func TestPrepareRegistryNeverPolicyRequiresLocalImage(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")

	var calls []dockerCall
	manager := &Manager{
		CommandRunner: func(_ context.Context, env map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
			calls = append(calls, dockerCall{Env: cloneMap(env), Args: append([]string(nil), args...)})
			return nil, []byte("Error response from daemon: No such image: " + CodexSandboxBaseImage), errors.New("exit status 1")
		},
	}

	_, err := manager.PrepareRegistryForImage(context.Background(), CodexSandboxBaseImage, "")
	if err == nil || !strings.Contains(err.Error(), "not available locally") || !strings.Contains(err.Error(), "pull policy is never") {
		t.Fatalf("PrepareRegistryForImage() error = %v", err)
	}
	wantCalls := []dockerCall{{Args: []string{"image", "inspect", CodexSandboxBaseImage}}}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("docker calls = %#v, want %#v", calls, wantCalls)
	}
}

func TestPrepareRegistryReturnsNonMissingInspectFailures(t *testing.T) {
	for _, policy := range []PullPolicy{PullPolicyMissing, PullPolicyNever} {
		t.Run(string(policy), func(t *testing.T) {
			t.Setenv(RegistryUsernameEnv, "ci-bot")
			t.Setenv(RegistryTokenEnv, "registry-secret")

			var calls []dockerCall
			manager := &Manager{
				CommandRunner: func(_ context.Context, env map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
					calls = append(calls, dockerCall{Env: cloneMap(env), Args: append([]string(nil), args...)})
					return nil, []byte("permission denied while trying to connect to the Docker daemon socket"), errors.New("exit status 1")
				},
			}

			_, err := manager.PrepareRegistryForImage(context.Background(), CodexSandboxBaseImage, policy)
			for _, want := range []string{"docker image inspect", CodexSandboxBaseImage, "permission denied"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("PrepareRegistryForImage() error = %v, want %q", err, want)
				}
			}
			wantCalls := []dockerCall{{Args: []string{"image", "inspect", CodexSandboxBaseImage}}}
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Fatalf("docker calls = %#v, want %#v", calls, wantCalls)
			}
		})
	}
}

func TestDockerImageInspectReportsMissing(t *testing.T) {
	for _, stderr := range []string{
		"Error response from daemon: No such image: example/image:v1",
		"Error: No such object: example/image:v1",
	} {
		if !dockerImageInspectReportsMissing([]byte(stderr)) {
			t.Errorf("dockerImageInspectReportsMissing(%q) = false, want true", stderr)
		}
	}
	if dockerImageInspectReportsMissing([]byte("permission denied while connecting to the Docker daemon")) {
		t.Fatal("permission failure was classified as a missing image")
	}
}

func TestPrepareRegistryCleansUpTemporaryDockerConfigOnPullFailure(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")

	tempRoot := t.TempDir()
	var dockerConfigDir string
	manager := &Manager{
		TempDir: func(dir, pattern string) (string, error) {
			var err error
			dockerConfigDir, err = os.MkdirTemp(tempRoot, pattern)
			return dockerConfigDir, err
		},
		CommandRunner: func(_ context.Context, _ map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
			if len(args) > 1 && args[0] == "image" && args[1] == "inspect" {
				return nil, []byte("missing"), errors.New("exit status 1")
			}
			if len(args) > 0 && args[0] == "pull" {
				return nil, []byte("denied"), errors.New("exit status 1")
			}
			return nil, nil, nil
		},
	}

	_, err := manager.PrepareRegistryForImage(context.Background(), DefaultSandboxBaseImage, "")
	if err == nil || !strings.Contains(err.Error(), "docker pull") || !strings.Contains(err.Error(), DefaultSandboxBaseImage) {
		t.Fatalf("PrepareRegistryForImage() error = %v, want pull failure with image", err)
	}
	if strings.Contains(err.Error(), "registry-secret") {
		t.Fatalf("error leaked token: %v", err)
	}
	if _, statErr := os.Stat(dockerConfigDir); !os.IsNotExist(statErr) {
		t.Fatalf("temporary Docker config still exists, stat err = %v", statErr)
	}
}

func TestCustomRegistryNeverReceivesConfiguredCredentials(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")
	var calls [][]string
	manager := &Manager{CommandRunner: func(_ context.Context, env map[string]string, stdin io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
		if len(env) != 0 || stdin != nil {
			t.Errorf("custom registry received credentials: env=%v", env)
		}
		calls = append(calls, append([]string(nil), args...))
		return nil, nil, nil
	}}
	session, err := manager.PrepareRegistryForImage(t.Context(), "registry.example.com/team/agent:v1", PullPolicyAlways)
	if err != nil {
		t.Fatal(err)
	}
	if session.DockerConfigDir != "" || len(calls) != 1 || strings.Join(calls[0], " ") != "pull registry.example.com/team/agent:v1" {
		t.Fatalf("session=%v calls=%v, want one plain pull", session, calls)
	}
}

func TestTemporaryLoginStaysInTemporaryDockerConfig(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "ci-bot")
	t.Setenv(RegistryTokenEnv, "registry-secret")
	checked := false
	manager := &Manager{
		TempDir: func(_, pattern string) (string, error) { return os.MkdirTemp(t.TempDir(), pattern) },
		CommandRunner: func(_ context.Context, env map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
			if args[0] != "login" {
				return nil, nil, nil
			}
			data, err := os.ReadFile(filepath.Join(env[dockerConfigEnvVariable], "config.json"))
			if err != nil {
				t.Fatalf("temporary Docker config missing before login: %v", err)
			}
			var cfg map[string]json.RawMessage
			if err := json.Unmarshal(data, &cfg); err != nil {
				t.Fatalf("temporary Docker config = %s: %v", data, err)
			}
			// An auth entry keeps Docker from using the platform credential store.
			if _, ok := cfg["credsStore"]; ok || !strings.Contains(string(cfg["auths"]), `"ghcr.io"`) {
				t.Fatalf("temporary Docker config = %s, want a ghcr.io auth entry and no credsStore", data)
			}
			checked = true
			return nil, nil, nil
		},
	}
	session, err := manager.PrepareRegistryForImage(t.Context(), DefaultSandboxBaseImage, PullPolicyAlways)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Cleanup() }()
	if !checked {
		t.Fatal("docker login was not run")
	}
}

func TestRegistryTokenRequiresUsername(t *testing.T) {
	t.Setenv(RegistryUsernameEnv, "")
	t.Setenv(RegistryTokenEnv, "registry-secret")
	manager := &Manager{CommandRunner: func(_ context.Context, _ map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
		if args[0] == "login" || args[0] == "pull" {
			t.Fatalf("docker %s ran without a username", args[0])
		}
		return nil, []byte("missing"), errors.New("exit status 1")
	}}
	_, err := manager.PrepareRegistryForImage(context.Background(), DefaultSandboxBaseImage, PullPolicyAlways)
	if err == nil || !strings.Contains(err.Error(), RegistryUsernameEnv) || strings.Contains(err.Error(), "registry-secret") {
		t.Fatalf("PrepareRegistryForImage() error = %v, want missing username without the token", err)
	}
}

func TestImageRegistry(t *testing.T) {
	for image, want := range map[string]string{
		DefaultSandboxBaseImage:                   "ghcr.io",
		"ghcr.io/team/agent@sha256:abc":           "ghcr.io",
		"registry.example.com:5000/agent:v1":      "registry.example.com:5000",
		"localhost/agent:dev":                     "localhost",
		"noca-agent:latest":                       "docker.io",
		"library/ubuntu:24.04":                    "docker.io",
		"123.dkr.ecr.us-east-2.amazonaws.com/a:b": "123.dkr.ecr.us-east-2.amazonaws.com",
	} {
		if got := ImageRegistry(image); got != want {
			t.Errorf("ImageRegistry(%q) = %q, want %q", image, got, want)
		}
	}
}

func TestEmbeddedFilesDoNotIncludeLocalExecutables(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	files, err := EmbeddedFiles(PackageConfig{})
	if err != nil {
		t.Fatalf("EmbeddedFiles() error = %v", err)
	}

	for _, name := range []string{
		"dist/computer-use-service",
		"dist/browser-use-service",
		"dist/terminal-use-service",
	} {
		if _, ok := files[name]; ok {
			t.Fatalf("did not expect %s to be included in embedded files", name)
		}
	}
}

func TestEnsureExtractedReusesSameHashAcrossSandboxNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	manager := NewManager()
	first, err := manager.EnsureExtracted(PackageConfig{SandboxName: "sbx_one"})
	if err != nil {
		t.Fatalf("EnsureExtracted() first error = %v", err)
	}
	second, err := manager.EnsureExtracted(PackageConfig{SandboxName: "sbx_two"})
	if err != nil {
		t.Fatalf("EnsureExtracted() second error = %v", err)
	}

	if first.Hash != second.Hash {
		t.Fatalf("hash mismatch: first=%q second=%q", first.Hash, second.Hash)
	}
	if first.Path != second.Path {
		t.Fatalf("path mismatch: first=%q second=%q", first.Path, second.Path)
	}
}

type dockerCall struct {
	Env   map[string]string
	Stdin string
	Args  []string
}

func cloneMap(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func TestProtectedRuntimeKeepsWorkspaceHomeAndSkillsWritableOutsideCode(t *testing.T) {
	native, err := EmbeddedFiles(PackageConfig{AgentRuntime: RuntimeNative})
	if err != nil {
		t.Fatalf("EmbeddedFiles(native) error = %v", err)
	}
	if !strings.Contains(native["Dockerfile"], "WORKDIR /app/workspace") {
		t.Fatal("native image must use a sandbox-writable OpenShell workspace")
	}
	if native[SandboxEnvFile] != "HOME=/sandbox\nNOCA_SKILLS_DIR=/app/skills\n" {
		t.Fatalf("native sandbox env = %q, want protected HOME and external skills", native[SandboxEnvFile])
	}
	if !strings.Contains(native["runtime.env"], `export NOCA_SKILLS_DIR="/app/skills"`) {
		t.Fatal("native runtime.env must point uploaded skills outside the agent package")
	}
	codex, err := EmbeddedFiles(PackageConfig{BaseImage: CodexSandboxBaseImage})
	if err != nil {
		t.Fatalf("EmbeddedFiles(codex) error = %v", err)
	}
	if codex[SandboxEnvFile] != "HOME=/app\n" || strings.Contains(codex["runtime.env"], "NOCA_SKILLS_DIR") {
		t.Fatalf("codex keeps its /app home and no native skills setting: env=%q", codex[SandboxEnvFile])
	}
}
