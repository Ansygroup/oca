// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package systemcmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLSOFPathUsesOnlyTrustedExecutableFiles(t *testing.T) {
	originalPaths := trustedLSOFPaths
	t.Cleanup(func() { trustedLSOFPaths = originalPaths })

	tempDir := t.TempDir()
	notExecutable := filepath.Join(tempDir, "not-executable")
	if err := os.WriteFile(notExecutable, []byte("test"), 0o600); err != nil {
		t.Fatalf("write non-executable candidate: %v", err)
	}
	executable := filepath.Join(tempDir, "lsof")
	if err := os.WriteFile(executable, []byte("test"), 0o700); err != nil {
		t.Fatalf("write executable candidate: %v", err)
	}

	trustedLSOFPaths = []string{
		filepath.Join(tempDir, "missing"),
		tempDir,
		notExecutable,
		executable,
	}

	got, err := LSOFPath()
	if err != nil {
		t.Fatalf("LSOFPath() error = %v", err)
	}
	if got != executable {
		t.Fatalf("LSOFPath() = %q, want %q", got, executable)
	}
}

func TestLSOFPathFailsWithoutTrustedExecutable(t *testing.T) {
	originalPaths := trustedLSOFPaths
	t.Cleanup(func() { trustedLSOFPaths = originalPaths })
	trustedLSOFPaths = []string{filepath.Join(t.TempDir(), "missing")}

	if _, err := LSOFPath(); err == nil {
		t.Fatal("LSOFPath() error = nil, want an error")
	}
}

func TestAWSCLIPathUsesOnlyTrustedExecutableFiles(t *testing.T) {
	originalPaths := trustedAWSCLIPaths
	t.Cleanup(func() { trustedAWSCLIPaths = originalPaths })

	executable := filepath.Join(t.TempDir(), "aws")
	if err := os.WriteFile(executable, []byte("test"), 0o700); err != nil {
		t.Fatalf("write executable candidate: %v", err)
	}
	trustedAWSCLIPaths = []string{executable}

	got, err := AWSCLIPath()
	if err != nil {
		t.Fatalf("AWSCLIPath() error = %v", err)
	}
	if got != executable {
		t.Fatalf("AWSCLIPath() = %q, want %q", got, executable)
	}
}

func TestAWSCLIPathFailsWithoutTrustedExecutable(t *testing.T) {
	originalPaths := trustedAWSCLIPaths
	t.Cleanup(func() { trustedAWSCLIPaths = originalPaths })
	trustedAWSCLIPaths = []string{filepath.Join(t.TempDir(), "missing")}

	if _, err := AWSCLIPath(); err == nil {
		t.Fatal("AWSCLIPath() error = nil, want an error")
	}
}

func TestDockerPathIgnoresPATH(t *testing.T) {
	originalPaths := trustedDockerPaths
	t.Cleanup(func() { trustedDockerPaths = originalPaths })
	trustedDir := t.TempDir()
	otherDir := t.TempDir()
	trusted := filepath.Join(trustedDir, "docker")
	if err := os.WriteFile(trusted, []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "docker"), []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", otherDir)
	trustedDockerPaths = []string{trusted}
	got, err := DockerPath()
	if err != nil || got != trusted {
		t.Fatalf("DockerPath() = %q, %v; want %q", got, err, trusted)
	}
}

func TestCosignPathIgnoresPATH(t *testing.T) {
	original := trustedCosignPaths
	t.Cleanup(func() { trustedCosignPaths = original })
	trustedDir, otherDir := t.TempDir(), t.TempDir()
	trusted := filepath.Join(trustedDir, "cosign")
	if err := os.WriteFile(trusted, []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "cosign"), []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", otherDir)
	trustedCosignPaths = []string{trusted}
	if got, err := CosignPath(); err != nil || got != trusted {
		t.Fatalf("CosignPath() = %q, %v", got, err)
	}
	trustedCosignPaths = []string{filepath.Join(trustedDir, "missing")}
	if _, err := CosignPath(); err == nil {
		t.Fatal("accepted PATH fallback")
	}
}

func TestGitHubCLIPathIgnoresPATH(t *testing.T) {
	original := trustedGitHubCLIPaths
	t.Cleanup(func() { trustedGitHubCLIPaths = original })
	trustedDir, otherDir := t.TempDir(), t.TempDir()
	trusted := filepath.Join(trustedDir, "gh")
	if err := os.WriteFile(trusted, []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "gh"), []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", otherDir)
	trustedGitHubCLIPaths = []string{trusted}
	if got, err := GitHubCLIPath(); err != nil || got != trusted {
		t.Fatalf("GitHubCLIPath() = %q, %v", got, err)
	}
	trustedGitHubCLIPaths = []string{filepath.Join(trustedDir, "missing")}
	if _, err := GitHubCLIPath(); err == nil {
		t.Fatal("accepted PATH fallback")
	}
}
