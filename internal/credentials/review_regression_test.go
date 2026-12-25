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

func TestImplicitSelectionRequiresAvailableBackend(t *testing.T) {
	for _, failure := range []error{ErrUnavailable, ErrLocked, context.Canceled} {
		t.Run(failure.Error(), func(t *testing.T) {
			store := &Store{Root: t.TempDir(), Backend: &MemoryBackend{Failure: failure}}
			if _, err := store.Create(context.Background(), "provider", "test", []byte("secret")); !errors.Is(err, failure) {
				t.Fatal(err)
			}
			if _, err := store.Configuration(); !errors.Is(err, ErrMissing) {
				t.Fatal("failed write persisted backend", err)
			}
			if _, err := store.Configure(context.Background(), "systemd"); err != nil {
				t.Fatal("explicit alternative blocked", err)
			}
		})
	}
}

func TestImplicitSelectionPersistsWorkingBackend(t *testing.T) {
	store := &Store{Root: t.TempDir(), Backend: &MemoryBackend{}}
	ref, err := store.Create(context.Background(), "provider", "test", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if value, err := store.Read(context.Background(), ref); err != nil || string(value) != "secret" {
		t.Fatal("readback failed", err)
	}
}

func TestMigrateCredentialsInLists(t *testing.T) {
	store := &Store{Root: t.TempDir(), Backend: &MemoryBackend{}}
	first := map[string]any{"api_key": "first-secret"}
	second := map[string]any{"api_key": "second-secret"}
	unrelated := map[string]any{"api_key": "unrelated-data"}
	doc := map[string]any{"models": []any{first, []any{second}}, "unrelated": []any{unrelated}}
	refs := []string{}
	changed, err := migrateFields(context.Background(), store, doc, "", &refs)
	if err != nil || !changed || len(refs) != 2 {
		t.Fatal("list migration incomplete", changed, len(refs), err)
	}
	assertMigratedListSecret(t, store, first, "first-secret")
	assertMigratedListSecret(t, store, second, "second-secret")
	if unrelated["api_key"] != "unrelated-data" {
		t.Fatal("unknown configuration modified")
	}
	changed, err = migrateFields(context.Background(), store, doc, "", &refs)
	if err != nil || changed || len(refs) != 2 {
		t.Fatal("migration is not idempotent", err)
	}
}

func assertMigratedListSecret(t *testing.T, store *Store, node map[string]any, want string) {
	t.Helper()
	if _, exists := node["api_key"]; exists {
		t.Fatal("literal remains")
	}
	ref, ok := node["api_key_ref"].(string)
	if !ok || !ValidReference(ref) {
		t.Fatal("reference missing")
	}
	actual, err := store.Read(context.Background(), ref)
	if err != nil || string(actual) != want {
		t.Fatal("migrated value mismatch", err)
	}
}

func TestOwnershipScanIncludesReadableMetadata(t *testing.T) {
	store := &Store{Root: t.TempDir(), Backend: &MemoryBackend{}}
	ref, err := store.Create(context.Background(), "provider", "test", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(store.Root, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"reference":"`+ref+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	owners, err := Owners(store.Root, ref)
	if err != nil || len(owners) != 1 || owners[0] != manifest {
		t.Fatal("public metadata ownership lost", owners, err)
	}
	if _, err := ReadPrivate(manifest, false); runtime.GOOS != "windows" && err == nil {
		t.Fatal("private reader accepted public metadata permissions")
	}
}
