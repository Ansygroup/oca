// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestControllerExecutableNamesRetainPublishedPackageCompatibility(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX launch script")
	}
	for legacy, current := range map[string]string{
		"computer-interaction-service": "computer_controller",
		"browser-use-service":          "browser_controller",
		"terminal-use-service":         "terminal_controller",
	} {
		t.Run(current, func(t *testing.T) {
			checkControllerExecutableCompatibility(t, legacy, current)
		})
	}
}

func checkControllerExecutableCompatibility(t *testing.T, legacy, current string) {
	t.Helper()
	stage := filepath.Join(t.TempDir(), "stage with spaces")
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	resolve := func() string {
		t.Helper()
		script := posixControllerExecutableResolver + "\nstage=$1\ncontroller_executable \"$2\""
		output, err := exec.Command("/bin/sh", "-c", script, "sh", stage, legacy).CombinedOutput()
		if err != nil {
			t.Fatalf("resolve executable: %v: %s", err, output)
		}
		return string(output)
	}
	if err := os.WriteFile(filepath.Join(stage, legacy), []byte("legacy"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got != legacy {
		t.Fatalf("published package executable = %q, want %q", got, legacy)
	}
	if err := os.WriteFile(filepath.Join(stage, current), []byte("controller"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got != current {
		t.Fatalf("controller package executable = %q, want %q", got, current)
	}
}
