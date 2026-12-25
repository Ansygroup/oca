// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpbroker

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVerifyRuntimeUsesComputeIdentityAndRejectsUnprotectedOrAmbiguousContainers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake executable")
	}
	directory := t.TempDir()
	log := filepath.Join(directory, "arguments")
	script := "#!/bin/sh\nif [ \"$3\" = ps ]; then printf '%s\\n' \"$TEST_CONTAINER_IDS\"; else printf '%s\\n' \"$*\" > \"$TEST_LOG\"; printf '%s\\n' \"$TEST_PROTECTION\"; fi\n"
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_LOG", log)
	t.Setenv("TEST_CONTAINER_IDS", "abc123")
	t.Setenv("TEST_PROTECTION", `{"protected":true}`)
	if err := VerifyRuntime(context.Background(), "unix:///managed", "instance", "gateway", "workspace"); err != nil {
		t.Fatal(err)
	}
	arguments, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(arguments), "exec --user 0 abc123 /usr/local/bin/python3 -I -S -c") {
		t.Fatalf("verification must bypass shell/user-site startup: %s", arguments)
	}
	t.Setenv("TEST_PROTECTION", `{"protected":false}`)
	if err := VerifyRuntime(context.Background(), "unix:///managed", "instance", "gateway", "workspace"); err == nil {
		t.Fatal("accepted mutable image")
	}
	t.Setenv("TEST_CONTAINER_IDS", "abc123\nother")
	if err := VerifyRuntime(context.Background(), "unix:///managed", "instance", "gateway", "workspace"); err == nil {
		t.Fatal("accepted ambiguous compute identity")
	}
}
