// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package openshell

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestFixedReleaseUsesComponentChecksumManifests(t *testing.T) {
	compat, err := CurrentCompatibility()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(compat.GatewayChecksumsURL, "/v0.1.4/openshell-gateway-checksums-sha256.txt") || !strings.HasSuffix(compat.SandboxChecksumsURL, "/v0.1.4/openshell-sandbox-checksums-sha256.txt") {
		t.Fatalf("unexpected checksum URLs: gateway=%q sandbox=%q", compat.GatewayChecksumsURL, compat.SandboxChecksumsURL)
	}
	gatewayManifest := []byte("b7760cb752a4363c2f21d32298dd0c683dc438f6edfd16c2e4242bc0baefbb7c  openshell-gateway-x86_64-unknown-linux-gnu.tar.gz\n22b7781249e3487085694d0f0f3797a0e549018b81144cd24b2f1118c730d1c7  openshell-gateway-aarch64-unknown-linux-gnu.tar.gz\nde8f90db9dd0d3b47855b2b6d2542660730917bd1249e53140300990a8690b94  openshell-gateway-aarch64-apple-darwin.tar.gz\n")
	sandboxManifest := []byte("559b8aaad3a8eeab45c511e7de531d9baa98a311282dcb0c2c5f38cc2d4ca355  openshell-sandbox-x86_64-unknown-linux-musl.tar.gz\n5e5d758d53c6abc6d7a936be907dafa9dfce10423289536f39b50abe294dfafd  openshell-sandbox-aarch64-unknown-linux-musl.tar.gz\n")
	for platform, want := range map[string]string{"linux-amd64": "b7760cb752a4363c2f21d32298dd0c683dc438f6edfd16c2e4242bc0baefbb7c", "linux-arm64": "22b7781249e3487085694d0f0f3797a0e549018b81144cd24b2f1118c730d1c7", "darwin-arm64": "de8f90db9dd0d3b47855b2b6d2542660730917bd1249e53140300990a8690b94"} {
		got, err := checksumForFilename(gatewayManifest, compat.GatewayAssets[platform].Filename)
		if err != nil || got != want {
			t.Fatalf("gateway checksum %s = %q, %v; want %q", platform, got, err, want)
		}
	}
	for platform, want := range map[string]string{"linux-amd64": "559b8aaad3a8eeab45c511e7de531d9baa98a311282dcb0c2c5f38cc2d4ca355", "linux-arm64": "5e5d758d53c6abc6d7a936be907dafa9dfce10423289536f39b50abe294dfafd"} {
		got, err := checksumForFilename(sandboxManifest, compat.SandboxAssets[platform].Filename)
		if err != nil || got != want {
			t.Fatalf("sandbox checksum %s = %q, %v; want %q", platform, got, err, want)
		}
	}
}

func TestResolveRuntimeRejectsUnsupportedPlatform(t *testing.T) {
	compat := Compatibility{
		OpenShellVersion: Version,
		Assets: map[string]Asset{
			"linux-amd64": {Platform: "linux-amd64"},
		},
	}

	_, err := assetForHost(compat)
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		if err != nil {
			t.Fatalf("assetForHost() error = %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected unsupported host error")
	}
}

func TestEnsureBinaryDownloadsVerifiesAndExtracts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	archive := makeArchive(t, "openshell", versionedScript("printf binary"))
	checksum := sha256.Sum256(archive)
	checksumText := fmt.Sprintf("%s  openshell-test.tar.gz\n", hex.EncodeToString(checksum[:]))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive":
			if _, err := w.Write(archive); err != nil {
				t.Fatalf("Write() error = %v", err)
			}
		case "/checksums":
			if _, err := w.Write([]byte(checksumText)); err != nil {
				t.Fatalf("Write() error = %v", err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &Runtime{
		compat: Compatibility{
			OpenShellVersion: Version,
			ChecksumsURL:     server.URL + "/checksums",
		},
		asset: Asset{
			Platform: "darwin-arm64",
			Filename: "openshell-test.tar.gz",
			URL:      server.URL + "/archive",
		},
		httpClient: server.Client(),
		stdout:     &bytes.Buffer{},
	}

	path, err := r.EnsureBinary(context.Background())
	if err != nil {
		t.Fatalf("EnsureBinary() error = %v", err)
	}

	bytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !strings.Contains(string(bytes), "printf binary") {
		t.Fatalf("binary contents = %q", string(bytes))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("binary permissions = %o, want 700", got)
	}
}

func TestEnsureBinaryFailsChecksumMismatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	archive := makeArchive(t, "openshell", versionedScript("printf binary"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive":
			if _, err := w.Write(archive); err != nil {
				t.Fatalf("Write() error = %v", err)
			}
		case "/checksums":
			if _, err := w.Write([]byte("deadbeef  openshell-test.tar.gz\n")); err != nil {
				t.Fatalf("Write() error = %v", err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &Runtime{
		compat: Compatibility{
			OpenShellVersion: Version,
			ChecksumsURL:     server.URL + "/checksums",
		},
		asset: Asset{
			Platform: "darwin-arm64",
			Filename: "openshell-test.tar.gz",
			URL:      server.URL + "/archive",
		},
		httpClient: server.Client(),
		stdout:     &bytes.Buffer{},
	}

	_, err := r.EnsureBinary(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid SHA-256 checksum") {
		t.Fatalf("error = %v, want invalid checksum", err)
	}
}

func TestEnsureBinaryReusesCachedBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, "darwin-arm64")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	path := filepath.Join(dir, "openshell")
	if err := os.WriteFile(path, []byte(versionedScript("printf cached")), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	r := &Runtime{
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: "darwin-arm64"},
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
	platform := "probe-timeout"
	dir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, platform)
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
		asset:               Asset{Platform: platform},
		versionProbeTimeout: 10 * time.Millisecond,
	}
	_, err := r.EnsureBinary(context.Background())
	if err == nil || !strings.Contains(err.Error(), "inconclusive") {
		t.Fatalf("EnsureBinary() error = %v, want inconclusive probe error", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("cached binary was removed after a timeout: %v", readErr)
	}
	if string(got) != contents {
		t.Fatalf("cached binary changed after a timeout")
	}
}

func TestCreateOwnedSandboxExplicitlyUsesDefaultWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("NEMOCLAW_OPENSHELL_BIN", "")
	argsPath := filepath.Join(t.TempDir(), "args")
	t.Setenv("ARGS_FILE", argsPath)

	platform := "test-default-workspace"
	cacheDir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, platform)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binaryPath := filepath.Join(cacheDir, "openshell")
	script := versionedScript(`printf '%s\n' "$@" > "$ARGS_FILE"; printf '{"id":"object-1","name":"one","workspace":"default","phase":"Ready"}'`)
	if err := os.WriteFile(binaryPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &Runtime{
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: platform},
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
	if err := os.WriteFile(filepath.Join(packagePath, "sandbox.env"), []byte("HOME=/sandbox\nNOCA_SKILLS_DIR=/app/skills\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateSandboxOwnedAtGatewayWithEnv(t.Context(), "noca-owned", "https://127.0.0.1:18080", "default", "one", packagePath, nil, nil); err != nil {
		t.Fatal(err)
	}
	hash, err := sandboxpkg.DirectoryHash(packagePath)
	if err != nil {
		t.Fatal(err)
	}
	tag := "localhost/noca/agent:" + hash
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
	wantPrefix := []string{"--gateway", "noca-owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "default", "sandbox", "create"}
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
	if !strings.Contains(strings.Join(args, "\n"), "--env\nNOCA_SKILLS_DIR=/app/skills\n") {
		t.Fatalf("create args = %#v, missing workload skills directory", args)
	}
}

func TestRunStreamsAndCapturesOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cacheDir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, "darwin-arm64")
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
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: "darwin-arm64"},
		stdout: &stdout,
		stderr: &stderr,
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
	cacheDir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, "darwin-arm64")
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
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: "darwin-arm64"},
		stdout: &stdout,
		stdin:  strings.NewReader("hello\n"),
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
	cacheDir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, "darwin-arm64")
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
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: "darwin-arm64"},
		stdout: &stdout,
		stdin:  strings.NewReader("hello\n"),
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
	cacheDir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, "darwin-arm64")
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
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: "darwin-arm64"},
		stdout: &stdout,
		stderr: &stderr,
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

func makeArchive(t *testing.T, name, contents string) []byte {
	t.Helper()

	var compressed bytes.Buffer
	gzw := gzip.NewWriter(&compressed)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(contents))}); err != nil {
		t.Fatalf("WriteHeader() error = %v", err)
	}
	if _, err := tw.Write([]byte(contents)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	return compressed.Bytes()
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
	dir := filepath.Join(os.Getenv("HOME"), ".noca", "openshell", Version, "darwin-arm64")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := versionedScript("echo '" + message + "' >&2; exit 1")
	if err := os.WriteFile(filepath.Join(dir, "openshell"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	r := &Runtime{
		compat: Compatibility{OpenShellVersion: Version},
		asset:  Asset{Platform: "darwin-arm64"},
		stdout: &output, stderr: &output,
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

func TestEmbeddedSupervisorPinMatchesRuntime(t *testing.T) {
	compatibility, err := CurrentCompatibility()
	if err != nil {
		t.Fatal(err)
	}
	if compatibility.SupervisorImage != SupervisorImage {
		t.Fatalf("embedded supervisor %q differs from runtime %q", compatibility.SupervisorImage, SupervisorImage)
	}
}
