// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package openshell

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed" // Enables the go:embed directive for compatibility.json.
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"ansy/oca/internal/buildinfo"
	"ansy/oca/internal/config"
	"ansy/oca/internal/sandboxpkg"
)

//go:embed compatibility.json
var compatibilityJSON []byte

const (
	// Version is the OpenShell release OCA is compatible with. It is a
	// compatibility contract only: OCA never downloads OpenShell.
	// Operators supply the binaries themselves (see EnsureBinary).
	Version                          = "v0.1.4"
	defaultBinaryVersionProbeTimeout = 10 * time.Second
	linuxAMD64Platform               = "linux-amd64"
	linuxARM64Platform               = "linux-arm64"
	outputFlag                       = "--output"
	runCommandErrorFormat            = "run %s %s: %w: %s"
)

type manifest struct {
	SchemaVersion    int    `json:"schema_version"`
	OpenShellVersion string `json:"openshell_version"`
	SandboxPackage   string `json:"sandbox_package"`
	HostAlias        string `json:"host_alias"`
	PolicyReadMode   string `json:"policy_read_mode"`
}

type Compatibility struct {
	OCAVersion       string `json:"oca_version"`
	OpenShellVersion string `json:"openshell_version"`
	SandboxPackage   string `json:"sandbox_package"`
	HostAlias        string `json:"host_alias,omitempty"`
	PolicyReadMode   string `json:"policy_read_mode,omitempty"`
}

type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

type Runtime struct {
	compat     Compatibility
	platform   string
	stdout     io.Writer
	stderr     io.Writer
	stdin      io.Reader
	execRunner func(context.Context, string, ...string) (Result, error)
	// versionProbeTimeout is optional and primarily supports bounded callers and
	// tests. A zero value uses defaultBinaryVersionProbeTimeout.
	versionProbeTimeout time.Duration
}

func CurrentCompatibility() (Compatibility, error) {
	return loadCompatibility()
}

func ResolveRuntime() (*Runtime, error) {
	return ResolveRuntimeWithWriters(os.Stdout, os.Stderr)
}

func ResolveRuntimeWithWriters(stdout, stderr io.Writer) (*Runtime, error) {
	compat, err := CurrentCompatibility()
	if err != nil {
		return nil, err
	}

	platform, err := platformForHost()
	if err != nil {
		return nil, err
	}

	return &Runtime{
		compat:   compat,
		platform: platform,
		stdout:   stdout,
		stderr:   stderr,
		stdin:    os.Stdin,
	}, nil
}

func (r *Runtime) CurrentCompatibility() Compatibility {
	return r.compat
}

// EnsureBinary resolves the operator-supplied OpenShell CLI. OCA never
// downloads OpenShell: the binary must already exist on this machine,
// either pointed to by OCA_OPENSHELL_BIN (legacy NEMOCLAW_OPENSHELL_BIN
// is also read) or discoverable in ~/.local/bin, $XDG_BIN_HOME, or
// PATH, and must report exactly Version. A regular file left in the
// cache by a pre-detachment download is not reused silently; point
// OCA_OPENSHELL_BIN at it to adopt it explicitly.
func (r *Runtime) EnsureBinary(ctx context.Context) (string, error) {
	cacheDir, binaryPath, err := r.prepareBinaryCache()
	if err != nil {
		return "", err
	}
	candidate, err := discoverExternalBinary(ctx, r.compat.OpenShellVersion, binaryPath, r.binaryVersionProbeTimeout())
	if err != nil {
		return "", err
	}
	if candidate == "" {
		hint := ""
		if info, statErr := os.Lstat(binaryPath); statErr == nil && info.Mode().IsRegular() {
			hint = fmt.Sprintf(" A previously downloaded binary exists at %s; set OCA_OPENSHELL_BIN to that path to adopt it explicitly.", binaryPath)
		}
		return "", fmt.Errorf("OpenShell %s binary not found: OCA does not download OpenShell; install it yourself and set OCA_OPENSHELL_BIN to its absolute path, or place it in ~/.local/bin or on PATH.%s", r.compat.OpenShellVersion, hint)
	}
	if candidate != binaryPath {
		if current, _ := filepath.EvalSymlinks(binaryPath); current != candidate {
			if err := installCacheSymlink(cacheDir, binaryPath, candidate); err != nil {
				return "", err
			}
		}
	}
	return binaryPath, nil
}

func (r *Runtime) prepareBinaryCache() (string, string, error) {
	cacheDir, err := config.EnsureDir(config.OpenShellCacheDir(r.compat.OpenShellVersion, r.platform))
	if err != nil {
		return "", "", err
	}
	if err := os.Chmod(cacheDir, 0o700); err != nil {
		return "", "", err
	}
	return cacheDir, filepath.Join(cacheDir, "openshell"), nil
}

// EnsureGatewayBinary resolves the operator-supplied host gateway
// executable. OCA never downloads it: set OCA_OPENSHELL_GATEWAY_BIN
// (legacy NEMOCLAW_OPENSHELL_GATEWAY_BIN is also read) or place
// openshell-gateway in ~/.local/bin or on PATH. It must report
// exactly Version and is reused through a cache symlink, never
// modified.
func (r *Runtime) EnsureGatewayBinary(ctx context.Context) (string, error) {
	platform := runtime.GOOS + "-" + runtime.GOARCH
	if !supportedPlatform(platform) {
		return "", fmt.Errorf("OpenShell gateway %s is unsupported on %s", Version, platform)
	}
	cacheDir, err := config.EnsureDir(config.OpenShellCacheDir(Version, platform))
	if err != nil {
		return "", err
	}
	return r.ensureComponent(ctx, cacheDir, "openshell-gateway", "OCA_OPENSHELL_GATEWAY_BIN", true)
}

// EnsureSandboxBinary resolves the operator-supplied Linux supervisor
// matching the Docker daemon architecture, which can differ from the
// host architecture on macOS. OCA never downloads it: set
// OCA_OPENSHELL_SANDBOX_BIN (legacy NEMOCLAW_OPENSHELL_SANDBOX_BIN is
// also read) to its absolute path. When it cannot be executed on this
// host its version cannot be probed; it is pinned by recorded SHA-256
// instead, and that limit is documented in docs/oca-migration.md.
func (r *Runtime) EnsureSandboxBinary(ctx context.Context, dockerArch string) (string, error) {
	platform := "linux-" + normalizeArch(dockerArch)
	if platform != linuxAMD64Platform && platform != linuxARM64Platform {
		return "", fmt.Errorf("OpenShell sandbox %s is unsupported for Docker architecture %q", Version, dockerArch)
	}
	cacheDir, err := config.EnsureDir(filepath.Join(config.OpenShellRootDir(), Version, "supervisor", platform))
	if err != nil {
		return "", err
	}
	probeOnHost := runtime.GOOS == "linux" && normalizeArch(runtime.GOARCH) == normalizeArch(dockerArch)
	return r.ensureComponent(ctx, cacheDir, "openshell-sandbox", "OCA_OPENSHELL_SANDBOX_BIN", probeOnHost)
}

func normalizeArch(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "x86_64", "x86-64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func (r *Runtime) ensureComponent(ctx context.Context, cacheDir, binaryName, overrideEnv string, probeOnHost bool) (string, error) {
	path := filepath.Join(cacheDir, binaryName)
	if ready, err := r.installComponentOverride(ctx, cacheDir, path, binaryName, overrideEnv, probeOnHost); ready || err != nil {
		return pathIfReady(path, ready), err
	}
	if probeOnHost {
		if candidate, err := discoverNamedBinary(ctx, binaryName, path, r.binaryVersionProbeTimeout()); err != nil {
			return "", err
		} else if candidate != "" {
			if err := installCacheSymlink(cacheDir, path, candidate); err != nil {
				return "", err
			}
			return path, nil
		}
	}
	if ready, err := r.validateCachedComponent(ctx, path, binaryName, probeOnHost); ready || err != nil {
		return pathIfReady(path, ready), err
	}
	hint := ""
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		hint = fmt.Sprintf(" A previously downloaded binary exists at %s; set %s to that path to adopt it explicitly.", path, overrideEnv)
	}
	return "", fmt.Errorf("%s %s not found: OCA does not download OpenShell; install it yourself and set %s to its absolute path.%s", binaryName, Version, overrideEnv, hint)
}

func pathIfReady(path string, ready bool) string {
	if ready {
		return path
	}
	return ""
}

// overrideValue reads an OCA_OPENSHELL_* override, falling back to the
// pre-detachment NEMOCLAW_* spelling.
func overrideValue(overrideEnv string) string {
	if value := strings.TrimSpace(os.Getenv(overrideEnv)); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv(strings.Replace(overrideEnv, "OCA_", "NEMOCLAW_", 1)))
}

func (r *Runtime) installComponentOverride(ctx context.Context, cacheDir, path, binaryName, overrideEnv string, probeOnHost bool) (bool, error) {
	override := overrideValue(overrideEnv)
	if override == "" {
		return false, nil
	}
	if !filepath.IsAbs(override) {
		return false, fmt.Errorf("%s must be an absolute path, got %q", overrideEnv, override)
	}
	resolved, err := filepath.EvalSymlinks(override)
	if err != nil {
		return false, fmt.Errorf("%s points at %q, which cannot be resolved: %w", overrideEnv, override, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return false, fmt.Errorf("%s points at %q, which is not an executable file", overrideEnv, override)
	}
	if resolved != path {
		if err := installCacheSymlink(cacheDir, path, resolved); err != nil {
			return false, err
		}
	}
	if err := r.verifyAndRecordComponent(ctx, path, binaryName, probeOnHost); err != nil {
		return false, err
	}
	return true, nil
}

// validateCachedComponent accepts only a cache symlink to an
// operator-supplied binary. A regular file in the cache (downloaded
// by a pre-detachment version) is never reused silently.
func (r *Runtime) validateCachedComponent(ctx context.Context, path, binaryName string, probeOnHost bool) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false, nil
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, nil
	}
	stat, err := os.Stat(target)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 == 0 {
		return false, nil
	}
	if probeOnHost {
		probeErr := binaryReportsVersionWithTimeout(ctx, path, Version, r.binaryVersionProbeTimeout())
		if probeErr == nil {
			return true, nil
		}
		if !isConfirmedVersionMismatch(probeErr) {
			return false, fmt.Errorf("validate cached %s without replacing it: %w", binaryName, probeErr)
		}
		return false, nil
	}
	return cachedHashMatches(path), nil
}

func (r *Runtime) verifyAndRecordComponent(ctx context.Context, path, binaryName string, probeOnHost bool) error {
	if probeOnHost {
		if err := binaryReportsVersionWithTimeout(ctx, path, Version, r.binaryVersionProbeTimeout()); err != nil {
			if isConfirmedVersionMismatch(err) {
				_ = os.Remove(path)
			}
			return fmt.Errorf("verify operator-supplied %s: %w", binaryName, err)
		}
	}
	binaryHash, err := hashFile(path)
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := writeAtomicFile(path+".sha256", []byte(binaryHash+"\n"), 0o600); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func cachedHashMatches(path string) bool {
	want, err := os.ReadFile(path + ".sha256")
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{64}\n$`).Match(want) {
		return false
	}
	got, err := hashFile(path)
	return err == nil && got == strings.TrimSpace(string(want))
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".openshell-metadata-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

func installCacheSymlink(cacheDir, binaryPath, target string) error {
	placeholder, err := os.CreateTemp(cacheDir, ".openshell-link-*")
	if err != nil {
		return err
	}
	tmp := placeholder.Name()
	if err := placeholder.Close(); err != nil {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return err
	}
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("link external OpenShell binary: %w", err)
	}
	if err := os.Rename(tmp, binaryPath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("install OpenShell binary link: %w", err)
	}
	dir, err := os.Open(cacheDir)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

// discoverExternalBinary finds the operator-supplied openshell CLI.
// An explicit OCA_OPENSHELL_BIN (or legacy NEMOCLAW_OPENSHELL_BIN)
// that is set but unusable is a hard error, never a silent fallthrough
// to another binary. Discovered candidates that report the wrong
// version are skipped; an inconclusive probe is surfaced.
func discoverExternalBinary(ctx context.Context, version, cachePath string, probeTimeout time.Duration) (string, error) {
	if explicit := overrideValue("OCA_OPENSHELL_BIN"); explicit != "" {
		if !filepath.IsAbs(explicit) {
			return "", fmt.Errorf("OCA_OPENSHELL_BIN must be an absolute path, got %q", explicit)
		}
		resolved, err := filepath.EvalSymlinks(explicit)
		if err != nil {
			return "", fmt.Errorf("OCA_OPENSHELL_BIN points at %q, which cannot be resolved: %w", explicit, err)
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return "", fmt.Errorf("OCA_OPENSHELL_BIN points at %q, which is not an executable file", explicit)
		}
		if err := binaryReportsVersionWithTimeout(ctx, resolved, version, probeTimeout); err != nil {
			return "", err
		}
		return resolved, nil
	}
	return discoverNamedBinary(ctx, "openshell", cachePath, probeTimeout)
}

// discoverNamedBinary searches ~/.local/bin, $XDG_BIN_HOME, PATH and
// the usual install prefixes for an operator-supplied binary that
// reports exactly Version.
func discoverNamedBinary(ctx context.Context, name, cachePath string, probeTimeout time.Duration) (string, error) {
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", name))
	}
	if xdgBin := strings.TrimSpace(os.Getenv("XDG_BIN_HOME")); filepath.IsAbs(xdgBin) {
		candidates = append(candidates, filepath.Join(xdgBin, name))
	}
	if path, err := exec.LookPath(name); err == nil {
		candidates = append(candidates, path)
	}
	candidates = append(candidates, "/opt/homebrew/bin/"+name, "/usr/local/bin/"+name, "/usr/bin/"+name)

	seen := map[string]bool{}
	for _, candidate := range candidates {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || resolved == cachePath || seen[resolved] {
			continue
		}
		seen[resolved] = true
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		err = binaryReportsVersionWithTimeout(ctx, resolved, Version, probeTimeout)
		if err == nil {
			return resolved, nil
		}
		if !isConfirmedVersionMismatch(err) {
			return "", err
		}
	}
	return "", nil
}

func supportedPlatform(platform string) bool {
	switch platform {
	case "darwin-arm64", linuxAMD64Platform, linuxARM64Platform:
		return true
	default:
		return false
	}
}

func platformForHost() (string, error) {
	platform := runtime.GOOS + "-" + runtime.GOARCH
	if !supportedPlatform(platform) {
		return "", fmt.Errorf(
			"OpenShell %s is not supported on host platform %s; OCA sandbox management is unavailable on this platform",
			Version,
			platform,
		)
	}
	return platform, nil
}

// SupervisorImageFromEnv resolves the operator-supplied supervisor
// image. OCA ships no default and never pulls one from NVIDIA: the
// operator builds or mirrors the OpenShell supervisor into a registry
// they control and pins it here by digest.
func SupervisorImageFromEnv() (string, error) {
	image := strings.TrimSpace(os.Getenv("OCA_OPENSHELL_SUPERVISOR_IMAGE"))
	if image == "" {
		return "", errors.New("OCA_OPENSHELL_SUPERVISOR_IMAGE is not set: OCA does not pull the OpenShell supervisor image from NVIDIA; build or mirror it into a registry you control and set OCA_OPENSHELL_SUPERVISOR_IMAGE to its digest-pinned reference (name@sha256:<digest>)")
	}
	if err := ValidateSupervisorImage(image); err != nil {
		return "", err
	}
	return image, nil
}

// ValidateSupervisorImage accepts only a digest-pinned image outside
// NVIDIA's registry, so no code path can pull the supervisor from
// ghcr.io/nvidia.
func ValidateSupervisorImage(image string) error {
	if strings.HasPrefix(strings.ToLower(image), "ghcr.io/nvidia/") {
		return fmt.Errorf("supervisor image %q is in NVIDIA's registry; mirror it into a registry you control and pin that reference instead", image)
	}
	name, digest, ok := strings.Cut(image, "@sha256:")
	if !ok || name == "" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(digest) {
		return fmt.Errorf("supervisor image %q must be digest-pinned as name@sha256:<64 hex digest>", image)
	}
	return nil
}

func binaryReportsVersionWithTimeout(ctx context.Context, path, version string, timeout time.Duration) error {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := binaryReportsVersion(probeCtx, path, version)
	if probeCtx.Err() != nil {
		return fmt.Errorf("probe OpenShell binary %s was inconclusive: %w", path, probeCtx.Err())
	}
	return err
}

type binaryVersionMismatchError struct {
	path     string
	reported string
	want     string
}

func (e *binaryVersionMismatchError) Error() string {
	return fmt.Sprintf("OpenShell binary %s reports %q, want exactly %s", e.path, e.reported, e.want)
}

func isConfirmedVersionMismatch(err error) bool {
	var mismatch *binaryVersionMismatchError
	return errors.As(err, &mismatch)
}

func binaryReportsVersion(ctx context.Context, path, version string) error {
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("probe OpenShell binary %s: %w", path, err)
	}
	want := strings.TrimPrefix(version, "v")
	reported := strings.TrimSpace(string(out))
	fields := strings.Fields(reported)
	if len(fields) == 0 || strings.TrimPrefix(fields[len(fields)-1], "v") != want {
		return &binaryVersionMismatchError{path: path, reported: reported, want: version}
	}
	return nil
}

func (r *Runtime) binaryVersionProbeTimeout() time.Duration {
	if r.versionProbeTimeout > 0 {
		return r.versionProbeTimeout
	}
	return defaultBinaryVersionProbeTimeout
}

// RunQuiet captures output without streaming it to the terminal. Errors retain
// the captured stderr so callers can report unexpected failures.
func (r *Runtime) RunQuiet(ctx context.Context, args ...string) (Result, error) {
	quiet := *r
	quiet.stdout, quiet.stderr = io.Discard, io.Discard
	return quiet.Run(ctx, args...)
}

func (r *Runtime) Run(ctx context.Context, args ...string) (Result, error) {
	binaryPath, err := r.EnsureBinary(ctx)
	if err != nil {
		return Result{}, err
	}

	runner := r.execRunner
	if runner == nil {
		runner = r.runCommand
	}

	return runner(ctx, binaryPath, args...)
}

// RunWithInput carries secret-bearing payloads on stdin, with diagnostics withheld.
func (r *Runtime) RunWithInput(ctx context.Context, input io.Reader, args ...string) (Result, error) {
	binary, err := r.EnsureBinary(ctx)
	if err != nil {
		return Result{}, err
	}
	command := exec.CommandContext(ctx, binary, args...)
	command.Stdin = input
	var stdout bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = io.Discard
	err = command.Run()
	result := Result{Stdout: stdout.String()}
	if command.ProcessState != nil {
		result.ExitCode = command.ProcessState.ExitCode()
	}
	if err != nil {
		return Result{}, errors.New("OpenShell stdin operation failed (diagnostics withheld)")
	}
	return result, nil
}

// RunWithEnv executes the pinned CLI with narrowly scoped environment
// overrides, used when importing an existing local mTLS bundle.
func (r *Runtime) RunWithEnv(ctx context.Context, env map[string]string, args ...string) (Result, error) {
	binaryPath, err := r.EnsureBinary(ctx)
	if err != nil {
		return Result{}, err
	}
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, writerOrDiscard(r.stdout))
	cmd.Stderr = io.MultiWriter(&stderr, writerOrDiscard(r.stderr))
	err = cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return result, fmt.Errorf(runCommandErrorFormat, binaryPath, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return result, nil
}

func (r *Runtime) CreateSandboxUntilReady(ctx context.Context, id, packagePath string) (Result, error) {
	return r.CreateSandboxUntilReadyWithEnv(ctx, id, packagePath, nil)
}

func (r *Runtime) CreateSandboxUntilReadyWithEnv(ctx context.Context, id, packagePath string, env map[string]string) (Result, error) {
	binaryPath, err := r.EnsureBinary(ctx)
	if err != nil {
		return Result{}, err
	}

	return r.createSandboxUntilReady(ctx, binaryPath, id, packagePath, env)
}

func (r *Runtime) CreateSandboxOwnedWithEnv(ctx context.Context, id, packagePath string, env, labels map[string]string) (Result, error) {
	return r.CreateSandboxOwnedAtGatewayWithEnv(ctx, "", "", "default", id, packagePath, env, labels)
}

func (r *Runtime) CreateSandboxOwnedAtGatewayWithEnv(ctx context.Context, gatewayName, gatewayEndpoint, workspace, id, packagePath string, env, labels map[string]string) (Result, error) {
	binary, err := r.EnsureBinary(ctx)
	if err != nil {
		return Result{}, err
	}
	image, err := r.buildSandboxImage(ctx, packagePath, env)
	if err != nil {
		return Result{}, err
	}
	args := make([]string, 0, 16+2*len(labels))
	if gatewayName != "" && gatewayEndpoint != "" {
		args = append(args, "--gateway", gatewayName, "--gateway-endpoint", gatewayEndpoint)
	}
	if workspace != "" {
		args = append(args, "--workspace", workspace)
	}
	args = append(args, "sandbox", "create", "--name", id, "--from", image, "--policy", filepath.Join(packagePath, "policy.yaml"), "--no-tty", "--no-auto-providers")
	// The supervisor replaces the image HOME with its writable workspace before
	// starting the SSH login shell. Configure HOME in the workload environment so
	// startup files remain immutable; env below belongs to the host CLI process.
	// The package also supplies settings needed by SSH commands, such as the
	// skill directory, because image ENV is not carried into their environment.
	args = append(args, sandboxEnvArgs(packagePath)...)
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--label", key+"="+labels[key])
	}
	args = append(args, outputFlag, "json")
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, writerOrDiscard(r.stdout))
	cmd.Stderr = io.MultiWriter(&stderr, writerOrDiscard(r.stderr))
	err = cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return result, fmt.Errorf(runCommandErrorFormat, binary, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return result, nil
}

func loadCompatibility() (Compatibility, error) {
	var data manifest
	decoder := json.NewDecoder(bytes.NewReader(compatibilityJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&data); err != nil {
		return Compatibility{}, fmt.Errorf("decode OpenShell compatibility manifest: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Compatibility{}, errors.New("decode OpenShell compatibility manifest: trailing data")
	}
	if data.SchemaVersion != 1 || data.OpenShellVersion != Version || data.HostAlias != "host.openshell.internal" || data.PolicyReadMode != "base" || data.SandboxPackage == "" {
		return Compatibility{}, errors.New("invalid embedded OpenShell v0.1.4 compatibility manifest")
	}
	return Compatibility{
		OCAVersion: buildinfo.Version, OpenShellVersion: data.OpenShellVersion,
		SandboxPackage: data.SandboxPackage,
		HostAlias:      data.HostAlias,
		PolicyReadMode: data.PolicyReadMode,
	}, nil
}

func (r *Runtime) runCommand(ctx context.Context, binary string, args ...string) (Result, error) {
	return r.runCommandWithIO(ctx, binary, r.stdout, r.stderr, args...)
}

func (r *Runtime) runCommandWithIO(ctx context.Context, binary string, stdoutWriter, stderrWriter io.Writer, args ...string) (Result, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if shouldAttachStdin(args) {
		cmd.Stdin = r.stdin
	}
	cmd.Stdout = io.MultiWriter(&stdout, writerOrDiscard(stdoutWriter))
	cmd.Stderr = io.MultiWriter(&stderr, writerOrDiscard(stderrWriter))

	err := cmd.Run()
	result := Result{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}

	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}

	if err != nil {
		return result, fmt.Errorf(runCommandErrorFormat, binary, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}

	return result, nil
}

func (r *Runtime) createSandboxUntilReady(ctx context.Context, binary, id, packagePath string, env map[string]string) (Result, error) {
	fromPath, err := r.buildSandboxImage(ctx, packagePath, env)
	if err != nil {
		return Result{}, err
	}
	policyPath := filepath.Join(packagePath, "policy.yaml")
	args := []string{"sandbox", "create", "--name", id, "--from", fromPath, "--policy", policyPath, "--no-tty", "--no-auto-providers", outputFlag, "json"}
	args = append(args, sandboxEnvArgs(packagePath)...)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, writerOrDiscard(r.stdout))
	cmd.Stderr = io.MultiWriter(&stderr, writerOrDiscard(r.stderr))

	err = cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return result, fmt.Errorf(runCommandErrorFormat, binary, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return result, nil
}

// isSandboxReady is retained as a read-only verifier for callers and tests. It
// is not used to race or terminate `sandbox create`; v0.1.4 waits for Ready.
func (r *Runtime) isSandboxReady(ctx context.Context, binary, id string) (bool, error) {
	result, err := r.runCommandWithIO(ctx, binary, io.Discard, io.Discard, "sandbox", "get", id, outputFlag, "json")
	if err != nil {
		return false, err
	}
	var value struct {
		Name  string `json:"name"`
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &value); err != nil {
		return false, fmt.Errorf("decode OpenShell sandbox status: %w", err)
	}
	return value.Name == id && strings.EqualFold(value.Phase, "ready"), nil
}

func shouldAttachStdin(args []string) bool {
	return len(args) >= 2 && args[0] == "sandbox" && args[1] == "connect"
}

func writerOrDiscard(writer io.Writer) io.Writer {
	if writer == nil {
		return io.Discard
	}
	return writer
}

// sandboxEnvArgs passes the package's optional sandbox.env KEY=VALUE lines to
// OpenShell. They are non-secret runtime settings such as HOME.
func sandboxEnvArgs(packagePath string) []string {
	data, err := os.ReadFile(filepath.Join(packagePath, "sandbox.env"))
	if err != nil {
		return nil
	}
	var args []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		args = append(args, "--env", line)
	}
	return args
}

// buildSandboxImage leaves registry credentials in the host environment only.
// Docker's cache keys include the immutable verified FROM and generated context.
func (r *Runtime) buildSandboxImage(ctx context.Context, packagePath string, env map[string]string) (string, error) {
	hash, err := sandboxpkg.DirectoryHash(packagePath)
	if err != nil {
		return "", fmt.Errorf("hash sandbox build context: %w", err)
	}
	image := "localhost/oca/agent:" + hash
	cmd := exec.CommandContext(ctx, "docker", "build", "--tag", image, "--file", filepath.Join(packagePath, "Dockerfile"), packagePath)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Stdout = writerOrDiscard(r.stdout)
	cmd.Stderr = writerOrDiscard(r.stderr)
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("build sandbox image: %w", err)
	}
	inspect := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", `{"id":"{{.Id}}","os":"{{.Os}}","architecture":"{{.Architecture}}"}`, image)
	inspect.Env = cmd.Env
	data, err := inspect.Output()
	if err != nil {
		return "", fmt.Errorf("inspect built sandbox image: %w", err)
	}
	var built struct {
		ID           string `json:"id"`
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	}
	if err := json.Unmarshal(data, &built); err != nil {
		return "", fmt.Errorf("decode built sandbox image: %w", err)
	}
	digest := strings.TrimPrefix(built.ID, "sha256:")
	if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != sha256.Size || digest == built.ID || built.OS != "linux" || (built.Architecture != "amd64" && built.Architecture != "arm64") {
		return "", errors.New("docker build did not produce a supported Linux image with an immutable SHA-256 ID")
	}
	// Address the exact inspected image, even if its cache tag is moved later.
	return built.ID, nil
}
