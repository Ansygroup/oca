// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ciconfig_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type installerFixture struct {
	script  string
	archive string
	member  string
	baseEnv string
	tagEnv  string
	target  string
}

func TestInstallersDownloadAndVerifyGitHubReleaseAssets(t *testing.T) {
	for _, fixture := range installerFixtures(t) {
		for _, version := range []string{"latest", "0.0.2", "v0.0.2-dev-v1"} {
			t.Run(fixture.script+"/"+version, func(t *testing.T) {
				runInstallerFixture(t, fixture, version, "valid")
			})
		}
	}
}

func TestInstallersRejectUnverifiedAssetsBeforeChangingTargets(t *testing.T) {
	for _, fixture := range installerFixtures(t) {
		for _, version := range []string{"latest", "0.0.2"} {
			for _, failure := range []string{"tampered", "missing_checksum", "duplicate_checksum", "service_release"} {
				t.Run(fixture.script+"/"+version+"/"+failure, func(t *testing.T) {
					runInstallerFixture(t, fixture, version, failure)
				})
			}
		}
	}
}

func installerFixtures(t *testing.T) []installerFixture {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("installers require a Linux or macOS POSIX shell")
	}
	for _, binary := range []string{"sh", "curl"} {
		if _, err := exec.LookPath(binary); err != nil {
			t.Skipf("%s is not installed", binary)
		}
	}
	return []installerFixture{
		{"install.sh", "noca_%s_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz", "noca", "NOCA_INSTALL_BASE_URL", "NOCA_INSTALL_VERSION", "bin/noca"},
		{"install-agent-skill.sh", "noca-cli.tar.gz", "SKILL.md", "NOCA_AGENT_SKILL_BASE_URL", "NOCA_AGENT_SKILL_VERSION", ".codex/skills/noca-cli/SKILL.md"},
	}
}

func runInstallerFixture(t *testing.T, fixture installerFixture, version, outcome string) {
	t.Helper()
	home := t.TempDir()
	target := filepath.Join(home, filepath.FromSlash(fixture.target))
	writeInstallerTarget(t, target, []byte("existing"))
	archiveName := fixture.archive
	if strings.Contains(archiveName, "%s") {
		archiveName = fmt.Sprintf(archiveName, installerVersion(version))
	}
	archive := installerArchive(t, fixture.member)
	checksums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), archiveName)
	server := httptest.NewServer(installerHandler(archiveName, archive, checksums, outcome, version))
	defer server.Close()
	t.Setenv("HOME", home)
	t.Setenv(fixture.baseEnv, server.URL)
	t.Setenv(fixture.tagEnv, version)
	t.Setenv("NOCA_INSTALL_DIR", filepath.Join(home, "bin"))
	t.Setenv("NOCA_AGENT_SKILL_AGENT", "codex")
	t.Setenv("NOCA_AGENT_SKILL_NAME", "noca-cli")
	command := exec.Command("sh", filepath.Join("..", "..", "scripts", fixture.script))
	output, err := command.CombinedOutput()
	assertInstallerResult(t, target, outcome, output, err)
}

func installerVersion(value string) string {
	if value == "latest" {
		return "0.0.2"
	}
	return strings.TrimPrefix(value, "v")
}

func installerHandler(archiveName string, archive []byte, checksums, outcome, version string) http.Handler {
	prefix := "/releases/latest/download/"
	if version != "latest" {
		prefix = "/releases/download/v" + installerVersion(version) + "/"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case prefix + "checksums.txt":
			serveInstallerChecksums(w, checksums, outcome)
		case prefix + archiveName:
			if outcome == "tampered" {
				_, _ = w.Write([]byte("changed archive"))
				return
			}
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	})
}

func serveInstallerChecksums(w http.ResponseWriter, checksums, outcome string) {
	switch outcome {
	case "missing_checksum":
		_, _ = fmt.Fprintln(w, "not a checksum")
	case "duplicate_checksum":
		_, _ = fmt.Fprint(w, checksums, checksums)
	case "service_release":
		w.WriteHeader(http.StatusNotFound)
	default:
		_, _ = fmt.Fprint(w, checksums)
	}
}

func assertInstallerResult(t *testing.T, target, outcome string, output []byte, err error) {
	t.Helper()
	want := "installed fixture"
	if outcome != "valid" {
		want = "existing"
		if err == nil {
			t.Fatalf("installer accepted %s: %s", outcome, output)
		}
	} else if err != nil {
		t.Fatalf("installer failed: %v: %s", err, output)
	}
	content, readErr := os.ReadFile(target)
	if readErr != nil || string(content) != want {
		t.Fatalf("installed content = %q, error = %v, want %q; output: %s", content, readErr, want, output)
	}
}

func writeInstallerTarget(t *testing.T, target string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func installerArchive(t *testing.T, member string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	content := []byte("installed fixture")
	if err := archive.WriteHeader(&tar.Header{Name: member, Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
