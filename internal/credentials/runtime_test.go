// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProtectedFileRestoresIdentityAfterRuntimeLoss(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux memory-backed runtime")
	}
	runtimeRoot, err := os.MkdirTemp("/dev/shm", "noca-test-")
	if err != nil {
		t.Skip("private tmpfs test directory unavailable")
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeRoot)
	t.Cleanup(func() { _ = os.RemoveAll(runtimeRoot) })
	store := &Store{Root: t.TempDir(), Backend: &MemoryBackend{}}
	ctx := context.Background()
	if _, err := store.Configure(ctx, "secret-service"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root, "tls.key")
	if err := WritePrivate(path, []byte("runtime-identity-marker")); err != nil {
		t.Fatal(err)
	}
	if err := store.ProtectFile(ctx, path, "gateway", "identity"); err != nil {
		t.Fatal(err)
	}
	ref, _ := ReadPrivate(path+".credential-ref", false)
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("key not replaced with runtime link")
	}
	if err := store.ReleaseProtectedFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("runtime key survived release")
	}
	if err := store.ProtectFile(ctx, path, "gateway", "identity"); err != nil {
		t.Fatal(err)
	}
	current, _ := ReadPrivate(path+".credential-ref", false)
	if string(current) != string(ref) {
		t.Fatal("restoration rotated identity")
	}
	value, err := os.ReadFile(path)
	if err != nil || string(value) != "runtime-identity-marker" {
		t.Fatal("restored identity differs")
	}
	checkProtectedIdentityConflict(t, store, path, ctx)
}

func checkProtectedIdentityConflict(t *testing.T, store *Store, path string, ctx context.Context) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivate(path, []byte("different-identity")); err != nil {
		t.Fatal(err)
	}
	if err := store.ProtectFile(ctx, path, "gateway", "identity"); !errors.Is(err, ErrConflict) {
		t.Fatal("stale reference replaced another identity", err)
	}
}

func TestLinuxPrivatePathsRejectLinkedParents(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux path contract")
	}
	root := t.TempDir()
	target := filepath.Join(root, "owned")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "redirect")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivate(filepath.Join(link, "secret"), []byte("synthetic")); !errors.Is(err, ErrDenied) {
		t.Fatal("linked parent accepted", err)
	}
	if _, err := os.Stat(filepath.Join(target, "secret")); !os.IsNotExist(err) {
		t.Fatal("symlink target changed")
	}
}
