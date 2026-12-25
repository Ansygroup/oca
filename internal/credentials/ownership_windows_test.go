// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsCreatedFileOwnerAndReadPermissions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "registry.yaml")
	if err := os.WriteFile(file, []byte("registry"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !ownedByUser(file, info) {
		t.Fatal("current token's newly created file rejected")
	}
	value, err := ReadPrivate(file, false)
	if err != nil || string(value) != "registry" {
		t.Fatal("Windows permission mapping rejected registry", err)
	}
}

func TestWindowsDefaultOwnerRejectsUnrelatedSID(t *testing.T) {
	sid, err := windows.StringToSid("S-1-0-0")
	if err != nil {
		t.Fatal(err)
	}
	if matchesDefaultOwner(windows.GetCurrentProcessToken(), sid) {
		t.Fatal("unrelated SID accepted")
	}
}
