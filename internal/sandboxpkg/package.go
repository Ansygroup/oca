// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxpkg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"ansy/oca/internal/config"
	"ansy/oca/internal/inferenceendpoint"
)

//go:embed assets/*
var embeddedAssets embed.FS

type ExtractedPackage struct {
	Name string
	Hash string
	Path string
}

// Native and Lite agent images use GHCR; Codex uses a locally built image.
const (
	DefaultImageRegistry    = "ghcr.io"
	DefaultAgentImageRepo   = DefaultImageRegistry + "/nvidia/noca"
	DefaultSandboxBaseImage = DefaultAgentImageRepo + ":latest"

	CodexSandboxImageRepo = "noca-codex"
	CodexSandboxImageTag  = "local"
	CodexSandboxBaseImage = CodexSandboxImageRepo + ":" + CodexSandboxImageTag
)

const (
	AWSSandboxBaseImage     = "noca-agent:latest"
	codexConfigFilename     = "codex_config.toml"
	dockerConfigEnvVariable = "DOCKER_CONFIG"
	cosignBinaryEnv         = "NOCA_COSIGN_BIN"
)

// Optional GHCR credentials, needed while the agent package is private. Without them the
// CLI uses the operator's existing Docker credentials (for example after
// `gh auth token | docker login ghcr.io -u <user> --password-stdin`).
const (
	RegistryUsernameEnv = "NOCA_REGISTRY_USERNAME"
	RegistryTokenEnv    = "NOCA_REGISTRY_TOKEN"
)

const (
	RuntimeNative = "native"
	RuntimeCodex  = "codex"
)

// ValidateRuntime rejects obsolete or missing runtime metadata instead of
// selecting an older configuration or command schema.
func ValidateRuntime(runtime string) error {
	if runtime != RuntimeNative && runtime != RuntimeCodex {
		return fmt.Errorf("unsupported sandbox agent runtime %q; recreate the sandbox with the current native, Lite, or Codex image", runtime)
	}
	return nil
}

func ImageHasTag(image string) bool {
	return strings.Contains(image, "@") || strings.Contains(image[strings.LastIndex(image, "/")+1:], ":")
}

// ValidateAgentImageOptions validates explicit image references before provisioning.
func ValidateAgentImageOptions(image, tag string, codex bool) error {
	if err := ValidateCodexImageSelection(image, codex); err != nil {
		return err
	}
	image = strings.TrimSpace(image)
	if image == "" {
		return nil
	}
	if ImageHasTag(image) && strings.TrimSpace(tag) != "" {
		return errors.New("--agent-image already contains a tag or digest; omit --base-tag")
	}
	return nil
}

// ValidateCodexImageSelection restricts Codex to its local image and requires
// explicit Codex runtime selection.
func ValidateCodexImageSelection(image string, codex bool) error {
	image = strings.TrimSpace(image)
	if codex {
		if image != "" && image != CodexSandboxBaseImage {
			return fmt.Errorf("--codex only supports the local image %q", CodexSandboxBaseImage)
		}
		return nil
	}
	ref := strings.SplitN(image, "@", 2)[0]
	name := ref[strings.LastIndex(ref, "/")+1:]
	imageRepo, _, _ := strings.Cut(name, ":")
	if imageRepo == CodexSandboxImageRepo {
		return fmt.Errorf("the Codex image %q requires --codex", ref)
	}
	return nil
}

func AgentImageRef(image, tag string) string {
	image, tag = strings.TrimSpace(image), strings.TrimSpace(tag)
	if image == "" {
		image = DefaultAgentImageRepo
	}
	if ImageHasTag(image) {
		return image
	}
	if tag == "" {
		tag = "latest"
	}
	return image + ":" + tag
}

func AgentImageForTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return DefaultSandboxBaseImage
	}
	return AgentImageRef("", tag)
}

type PackageConfig struct {
	BaseImage    string
	SandboxName  string
	AgentRuntime string
}

type Manager struct {
	CommandRunner DockerCommandRunner
	CosignBinary  string
	CosignRunner  CosignCommandRunner
	Stdout        io.Writer
	TempDir       func(string, string) (string, error)
}

type DockerCommandRunner func(context.Context, map[string]string, io.Reader, io.Writer, ...string) ([]byte, []byte, error)

type RegistrySession struct {
	DockerConfigDir string
}

type PullPolicy string

const (
	PullPolicyAlways  PullPolicy = "always"
	PullPolicyMissing PullPolicy = "missing"
	PullPolicyNever   PullPolicy = "never"
)

func ParsePullPolicy(value string) (PullPolicy, error) {
	policy := PullPolicy(strings.ToLower(strings.TrimSpace(value)))
	switch policy {
	case "":
		return "", nil
	case PullPolicyAlways, PullPolicyMissing, PullPolicyNever:
		return policy, nil
	default:
		return "", fmt.Errorf("invalid sandbox image pull policy %q; expected always, missing, or never", value)
	}
}

func DefaultPullPolicy(image string) PullPolicy {
	image = strings.TrimSpace(image)
	if image == CodexSandboxBaseImage {
		return PullPolicyNever
	}
	if strings.Contains(image, "@") {
		return PullPolicyMissing
	}
	lastSlash := strings.LastIndex(image, "/")
	lastColon := strings.LastIndex(image, ":")
	if lastColon <= lastSlash || strings.EqualFold(strings.TrimSpace(image[lastColon+1:]), "latest") {
		return PullPolicyAlways
	}
	return PullPolicyMissing
}

func (s RegistrySession) Env() map[string]string {
	if strings.TrimSpace(s.DockerConfigDir) == "" {
		return nil
	}
	return map[string]string{dockerConfigEnvVariable: s.DockerConfigDir}
}

func (s RegistrySession) Cleanup() error {
	if strings.TrimSpace(s.DockerConfigDir) == "" {
		return nil
	}
	return os.RemoveAll(s.DockerConfigDir)
}

func NewManager() *Manager {
	return &Manager{CosignBinary: strings.TrimSpace(os.Getenv(cosignBinaryEnv))}
}

// PrepareRegistryForImage makes the sandbox base image available under the pull policy.
// For images in the default registry with credentials configured, the pull uses a temporary
// Docker login that the returned session removes; otherwise it uses the operator's Docker
// credentials.
func (m *Manager) PrepareRegistryForImage(ctx context.Context, image string, requestedPolicy PullPolicy) (RegistrySession, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return RegistrySession{}, errors.New("prepare registry: image is required")
	}
	policy, err := ParsePullPolicy(string(requestedPolicy))
	if err != nil {
		return RegistrySession{}, err
	}
	if policy == "" {
		policy = DefaultPullPolicy(image)
	}
	m.progressf("  [progress] sandbox image pull policy is %s for %s\n", policy, image)

	if policy != PullPolicyAlways {
		available, err := m.checkLocalImage(ctx, image, policy)
		if err != nil || available {
			return RegistrySession{}, err
		}
	} else {
		m.progressf("  [progress] refreshing sandbox base image from the registry\n")
	}
	// Configured credentials are only sent to the default registry; custom registries
	// use the operator's Docker credentials.
	var username, token string
	if ImageRegistry(image) == DefaultImageRegistry {
		if username, token, err = registryCredentials(); err != nil {
			return RegistrySession{}, err
		}
	}
	if token == "" {
		if _, stderr, err := m.runDocker(ctx, nil, nil, m.Stdout, "pull", image); err != nil {
			return RegistrySession{}, dockerCommandError("docker pull", image, stderr, err)
		}
		return RegistrySession{}, nil
	}
	return m.pullWithLogin(ctx, image, DefaultImageRegistry, username, token)
}

func registryCredentials() (string, string, error) {
	username := strings.TrimSpace(os.Getenv(RegistryUsernameEnv))
	token := strings.TrimSpace(os.Getenv(RegistryTokenEnv))
	if token != "" && username == "" {
		return "", "", fmt.Errorf("%s is set; also set %s for the registry login", RegistryTokenEnv, RegistryUsernameEnv)
	}
	return username, token, nil
}

// ImageRegistry returns the registry host of an image reference, as Docker resolves it.
func ImageRegistry(image string) string {
	first, _, found := strings.Cut(strings.TrimSpace(image), "/")
	if found && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

func temporaryDockerConfig(registry string) []byte {
	return []byte(`{"auths":{` + strconv.Quote(registry) + `:{}}}`)
}

func (m *Manager) pullWithLogin(ctx context.Context, image, registry, username, token string) (RegistrySession, error) {
	m.progressf("  [progress] creating temporary Docker auth config\n")
	tempDir := os.MkdirTemp
	if m.TempDir != nil {
		tempDir = m.TempDir
	}
	dockerConfigDir, err := tempDir("", "noca-docker-auth-*")
	if err != nil {
		return RegistrySession{}, fmt.Errorf("create temporary Docker config: %w", err)
	}
	session := RegistrySession{DockerConfigDir: dockerConfigDir}
	// Without an auth entry, Docker falls back to the platform credential store (for
	// example the macOS keychain) and the login would outlive this temporary config.
	if err := os.WriteFile(filepath.Join(dockerConfigDir, "config.json"), temporaryDockerConfig(registry), 0o600); err != nil {
		_ = session.Cleanup()
		return RegistrySession{}, fmt.Errorf("write temporary Docker config: %w", err)
	}

	env := session.Env()
	m.progressf("  [progress] logging Docker into %s as %s\n", registry, username)
	if _, stderr, err := m.runDocker(ctx, env, strings.NewReader(token), nil, "login", registry, "-u", username, "--password-stdin"); err != nil {
		_ = session.Cleanup()
		return RegistrySession{}, dockerCommandError("docker login", registry, stderr, err)
	}
	m.progressf("  [progress] Docker registry login succeeded\n")

	m.progressf("  [progress] pulling sandbox base image %s\n", image)
	if _, stderr, err := m.runDocker(ctx, env, nil, m.Stdout, "pull", image); err != nil {
		_ = session.Cleanup()
		return RegistrySession{}, dockerCommandError("docker pull", image, stderr, err)
	}
	m.progressf("  [progress] sandbox base image is available locally\n")

	return session, nil
}

func (m *Manager) checkLocalImage(ctx context.Context, image string, policy PullPolicy) (bool, error) {
	m.progressf("  [progress] checking for sandbox base image %s\n", image)
	_, stderr, err := m.runDocker(ctx, nil, nil, nil, "image", "inspect", image)
	if err == nil {
		m.progressf("  [progress] sandbox base image already exists locally; skipping registry login and pull\n")
		return true, nil
	}
	if !dockerImageInspectReportsMissing(stderr) {
		return false, dockerCommandError("docker image inspect", image, stderr, err)
	}
	if policy == PullPolicyNever {
		return false, fmt.Errorf("sandbox base image %s is not available locally and pull policy is never", image)
	}
	m.progressf("  [progress] sandbox base image not found locally; registry pull required\n")
	return false, nil
}

func (m *Manager) runDocker(ctx context.Context, env map[string]string, stdin io.Reader, output io.Writer, args ...string) ([]byte, []byte, error) {
	runner := m.CommandRunner
	if runner == nil {
		runner = runDockerCommand
	}
	return runner(ctx, env, stdin, output, args...)
}

func runDockerCommand(ctx context.Context, env map[string]string, stdin io.Reader, output io.Writer, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if output == nil {
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	} else {
		cmd.Stdout = io.MultiWriter(&stdout, output)
		cmd.Stderr = io.MultiWriter(&stderr, output)
	}
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func (m *Manager) progressf(format string, args ...any) {
	if m.Stdout == nil {
		return
	}
	_, _ = fmt.Fprintf(m.Stdout, format, args...)
}

func dockerCommandError(action, target string, stderr []byte, err error) error {
	message := strings.TrimSpace(string(stderr))
	if message == "" {
		return fmt.Errorf("%s %s: %w", action, target, err)
	}
	return fmt.Errorf("%s %s: %w: %s", action, target, err, message)
}

func dockerImageInspectReportsMissing(stderr []byte) bool {
	message := strings.ToLower(string(stderr))
	return strings.Contains(message, "no such image") || strings.Contains(message, "no such object")
}

func (m *Manager) EnsureExtracted(cfg PackageConfig) (ExtractedPackage, error) {
	files, err := EmbeddedFiles(cfg)
	if err != nil {
		return ExtractedPackage{}, err
	}

	hash := packageHash(files)
	dstDir, err := config.EnsureDir(config.SandboxPackageCacheDir(hash))
	if err != nil {
		return ExtractedPackage{}, err
	}

	if existingHash, err := DirectoryHash(dstDir); err == nil && existingHash == hash {
		return ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: hash,
			Path: dstDir,
		}, nil
	}

	for name, contents := range files {
		fullPath := filepath.Join(dstDir, name)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			return ExtractedPackage{}, fmt.Errorf("create sandbox package dir for %s: %w", name, err)
		}
		if err := os.WriteFile(fullPath, []byte(contents), 0o644); err != nil {
			return ExtractedPackage{}, fmt.Errorf("write sandbox package file %s: %w", name, err)
		}
	}

	return ExtractedPackage{
		Name: "noca-ubuntu-24.04",
		Hash: hash,
		Path: dstDir,
	}, nil
}

func packageHash(files map[string]string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	h := sha256.New()
	for _, name := range names {
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write([]byte(files[name]))
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil))
}

func DirectoryHash(root string) (string, error) {
	entries := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}

		bytes, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		entries[filepath.ToSlash(rel)] = string(bytes)
		return nil
	})
	if err != nil {
		return "", err
	}

	if len(entries) == 0 {
		return "", fmt.Errorf("sandbox package directory %s was empty", root)
	}

	return packageHash(entries), nil
}

func EmbeddedFiles(cfg PackageConfig) (map[string]string, error) {
	if cfg.AgentRuntime != "" {
		if err := ValidateRuntime(cfg.AgentRuntime); err != nil {
			return nil, err
		}
	}
	files := make(map[string]string)
	err := fs.WalkDir(embeddedAssets, "assets", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}

		bytes, err := embeddedAssets.ReadFile(path)
		if err != nil {
			return err
		}

		name := strings.TrimPrefix(filepath.ToSlash(path), "assets/")
		files[name] = strings.TrimSuffix(string(bytes), "\n") + "\n"
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load embedded sandbox assets: %w", err)
	}
	for name, content := range files {
		content = strings.ReplaceAll(content, "http://host.openshell.internal:8090/v1", inferenceendpoint.BaseURL)
		content = strings.ReplaceAll(content, "ROUTER_HOST", inferenceendpoint.Host)
		content = strings.ReplaceAll(content, "ROUTER_PORT", inferenceendpoint.Port)
		files[name] = content
	}
	if nativeRuntime(cfg) {
		files["Dockerfile"] += "\nUSER root\nCOPY prepare_native_skills.py /tmp/prepare_native_skills.py\nRUN python3 /tmp/prepare_native_skills.py && rm /tmp/prepare_native_skills.py\nUSER sandbox\n"
		files["Dockerfile"] += "\nRUN umask 077 && mkdir -p /sandbox/.noca/mcp && printf 'servers: {}\\n' > /sandbox/.noca/mcp/servers.yaml\n"
		files["Dockerfile"] += "\nRUN python3 -m noca_agent list --help >/dev/null && python3 -m noca_agent --config /app/config/config.toml --state-dir /app/.noca_runs config --check >/dev/null\n"
	}
	if codexRuntime(cfg) {
		files["Dockerfile"] += "\nUSER root\nRUN mkdir -p /app/.codex-home && chown -R sandbox:sandbox /app/.codex-home\nUSER sandbox\n"
		files["Dockerfile"] += "\nUSER root\nCOPY prepare_codex_runtime.py /tmp/prepare_codex_runtime.py\nRUN python3 /tmp/prepare_codex_runtime.py && rm /tmp/prepare_codex_runtime.py\nUSER sandbox\n"
		files["Dockerfile"] += "\nRUN python3 /app/run_with_harness.py --help | grep -q -- --state-dir\n"
	}
	files["Dockerfile"] = dockerfileWithBaseImage(files["Dockerfile"], baseImage(cfg))
	files[codexConfigFilename] = codexConfig(cfg, files[codexConfigFilename])
	if strings.TrimSpace(files[codexConfigFilename]) != "" {
		files[".codex/config.toml"] = files[codexConfigFilename]
	}
	files["runtime.env"] = runtimeEnv(cfg)
	files[SandboxEnvFile] = sandboxEnv(cfg)
	return files, nil
}

// SandboxEnvFile lists KEY=VALUE pairs passed to OpenShell when creating the sandbox.
const SandboxEnvFile = "sandbox.env"

func nativeRuntime(cfg PackageConfig) bool {
	return cfg.AgentRuntime == RuntimeNative || (cfg.AgentRuntime == "" && baseImage(cfg) != CodexSandboxBaseImage)
}

// OpenShell sets HOME to the writable workspace. Native agents keep HOME on the
// root-owned /sandbox so login-shell startup files cannot be replaced by workload
// processes; Codex keeps its previous /app home, where its configuration lives.
func sandboxEnv(cfg PackageConfig) string {
	if nativeRuntime(cfg) {
		return "HOME=/sandbox\nNOCA_SKILLS_DIR=/app/skills\n"
	}
	return "HOME=/app\n"
}

func baseImage(cfg PackageConfig) string {
	if strings.TrimSpace(cfg.BaseImage) != "" {
		return strings.TrimSpace(cfg.BaseImage)
	}
	return DefaultSandboxBaseImage
}

func dockerfileWithBaseImage(contents, image string) string {
	return strings.Replace(contents, "ARG BASE_IMAGE="+DefaultSandboxBaseImage, "ARG BASE_IMAGE="+image, 1)
}

func codexConfig(cfg PackageConfig, contents string) string {
	if codexRuntime(cfg) {
		return contents
	}
	return ""
}

func codexRuntime(cfg PackageConfig) bool {
	return cfg.AgentRuntime == RuntimeCodex || (cfg.AgentRuntime == "" && baseImage(cfg) == CodexSandboxBaseImage)
}

func runtimeEnv(cfg PackageConfig) string {
	lines := []string{
		`export OPENSHELL=true`,
		`export PYTHONPATH="/app:${PYTHONPATH:-}"`,
		`if [ -n "${ALL_PROXY:-}" ] && [ -z "${all_proxy:-}" ]; then export all_proxy="$ALL_PROXY"; fi`,
		`if [ -n "${HTTP_PROXY:-}" ] && [ -z "${http_proxy:-}" ]; then export http_proxy="$HTTP_PROXY"; fi`,
		`if [ -n "${HTTPS_PROXY:-}" ] && [ -z "${https_proxy:-}" ]; then export https_proxy="$HTTPS_PROXY"; fi`,
	}
	if nativeRuntime(cfg) {
		// Uploaded skills live outside the immutable agent package.
		lines = append(lines, `export NOCA_SKILLS_DIR="/app/skills"`)
	}
	return strings.Join(lines, "\n") + "\n"
}
