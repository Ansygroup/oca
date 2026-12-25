// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ciconfig_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryFileNamesSupportWindows(t *testing.T) {
	root := filepath.Join("..", "..")
	command := exec.Command("git", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Split(string(output), "\x00") {
		if name == "" {
			continue
		}
		// Include unstaged new files and exclude deleted paths during local work.
		if _, err := os.Lstat(filepath.Join(root, name)); os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		for _, part := range strings.Split(name, "/") {
			if invalidWindowsFileName(part) {
				t.Errorf("repository path %q contains Windows-incompatible name %q", name, part)
			}
		}
	}
}

func invalidWindowsFileName(name string) bool {
	if strings.ContainsAny(name, `<>:"\|?*`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return true
	}
	for _, character := range name {
		if character < 32 {
			return true
		}
	}
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func TestWindowsFileNameValidation(t *testing.T) {
	for _, name := range []string{"openssh-client@1:9.6p1-3ubuntu13.20", "NUL.txt", "com1", "file.", "file ", "bad\\name", "bad\x01name"} {
		if !invalidWindowsFileName(name) {
			t.Errorf("Windows-incompatible name %q was accepted", name)
		}
	}
	for _, name := range []string{"openssh-client@1-9.6p1-3ubuntu13.20", "LICENSE-MIT", "common", "component@1.2.3"} {
		if invalidWindowsFileName(name) {
			t.Errorf("Windows-compatible name %q was rejected", name)
		}
	}
}
