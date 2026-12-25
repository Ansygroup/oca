// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRootManagedAncestorSymlink(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to exercise trusted system directories")
	}
	base, err := os.MkdirTemp("/root", "noca-parents-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	target := filepath.Join(base, "var-home")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "home")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(link, "user", "credentials")
	if err := EnsureDirectory(destination); err != nil {
		t.Fatal("trusted system link rejected", err)
	}
	if err := WritePrivate(filepath.Join(destination, "key"), []byte("secret")); err != nil {
		t.Fatal(err)
	}
	assertUnsafeSystemLinkRejected(t, link, target, destination)
}

func assertUnsafeSystemLinkRejected(t *testing.T, link, target, destination string) {
	t.Helper()
	if err := os.Chmod(target, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := validateParents(filepath.Join(destination, "key")); !errors.Is(err, ErrDenied) {
		t.Fatal("writable target accepted", err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Lchown(link, 12345, 12345); err != nil {
		t.Fatal(err)
	}
	if err := validateParents(filepath.Join(destination, "key")); !errors.Is(err, ErrDenied) {
		t.Fatal("untrusted link owner accepted", err)
	}
}

func TestAncestorSymlinkThroughWritableDirectoryRejected(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "home")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDirectory(filepath.Join(link, "credentials")); !errors.Is(err, ErrDenied) {
		t.Fatal("user-managed ancestor accepted", err)
	}
}
