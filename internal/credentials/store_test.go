// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type MemoryBackend struct {
	mu       sync.Mutex
	Values   map[string][]byte
	Failure  error
	OnCreate func()
}

type lostReadback struct{ MemoryBackend }

func (b *lostReadback) Read(context.Context, string) ([]byte, error) { return nil, ErrUnavailable }

func TestUnacknowledgedWriteLeavesRecoverableReferenceWithoutSecret(t *testing.T) {
	backend := &lostReadback{}
	store := &Store{Root: t.TempDir(), Backend: backend}
	if _, err := store.Configure(context.Background(), "secret-service"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(context.Background(), "provider", "interrupted", []byte("staged-secret-marker")); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	entries, err := store.Generations()
	if err != nil || len(entries) != 1 || entries[0].State != "staging" {
		t.Fatal("uncertain generation not journaled", err)
	}
	if string(backend.Values[entries[0].Reference]) != "staged-secret-marker" {
		t.Fatal("staged generation cannot be recovered")
	}
}

func (b *MemoryBackend) Probe(context.Context) error { return b.Failure }
func (b *MemoryBackend) Read(_ context.Context, ref string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Failure != nil {
		return nil, b.Failure
	}
	value, ok := b.Values[ref]
	if !ok {
		return nil, ErrMissing
	}
	return append([]byte(nil), value...), nil
}
func (b *MemoryBackend) Create(_ context.Context, ref string, value []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Failure != nil {
		return b.Failure
	}
	if b.Values == nil {
		b.Values = map[string][]byte{}
	}
	if _, ok := b.Values[ref]; ok {
		return ErrConflict
	}
	b.Values[ref] = append([]byte(nil), value...)
	if b.OnCreate != nil {
		hook := b.OnCreate
		b.OnCreate = nil
		hook()
	}
	return nil
}
func (b *MemoryBackend) Delete(_ context.Context, ref string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Failure != nil {
		return b.Failure
	}
	delete(b.Values, ref)
	return nil
}

func TestReferencesIsolateNamespaceAndKeepValuesOffDisk(t *testing.T) {
	ctx := context.Background()
	backend := &MemoryBackend{}
	store := &Store{Root: t.TempDir(), Backend: backend}
	if _, err := store.Configure(ctx, "secret-service"); err != nil {
		t.Fatal(err)
	}
	ref, err := store.Create(ctx, "provider", "renamable-display-independent-id", []byte("synthetic-credential-marker"))
	if err != nil {
		t.Fatal(err)
	}
	if !ValidReference(ref) {
		t.Fatal("invalid generated reference")
	}
	backend.Values[ref] = []byte{}
	if _, err := store.Read(ctx, ref); !errors.Is(err, ErrCorrupt) {
		t.Fatal("empty saved value did not fail closed", err)
	}
	backend.Values[ref] = []byte("synthetic-credential-marker")
	actual, err := store.Read(ctx, ref)
	if err != nil || string(actual) != "synthetic-credential-marker" {
		t.Fatal("readback failed", err)
	}
	other := &Store{Root: t.TempDir(), Backend: backend}
	if _, err := other.Configure(ctx, "secret-service"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Read(ctx, ref); !errors.Is(err, ErrDenied) {
		t.Fatal("cross-namespace read was not denied", err)
	}
	checkCredentialMarkerAbsent(t, store.Root)

	if err := store.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(ctx, ref); !errors.Is(err, ErrMissing) {
		t.Fatal("deleted secret remains accessible", err)
	}
}

func TestLockedBackendDoesNotCreatePlaintextFallback(t *testing.T) {
	store := &Store{Root: t.TempDir(), Backend: &MemoryBackend{Failure: ErrLocked}}
	if _, err := store.Configure(context.Background(), "secret-service"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(context.Background(), "vm", "vm-1", []byte("never-on-disk")); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Root, "credentials.json")); !os.IsNotExist(err) {
		t.Fatal("fallback file created")
	}
}

func TestPrivateReadRejectsSymlinkWithoutChmoddingTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	link := filepath.Join(root, "link")
	if err := os.WriteFile(target, []byte("private"), 0o644); err != nil {
		t.Fatal(err)
	}
	// WriteFile is subject to umask; set the exact mode the test asserts on.
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivate(link, true); err == nil {
		t.Fatal("symlink accepted")
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0o644 {
		t.Fatal("symlink target was modified")
	}
	if err := WritePrivate(link, []byte("replacement")); err == nil {
		t.Fatal("write accepted linked destination")
	}
	if _, err := NewLock(link); err == nil {
		t.Fatal("linked lock file accepted")
	}
}

func TestMigrationPreservesAConcurrentSourceChange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "agent.toml")
	original := "[models.default]\napi_key='old-synthetic'\n"
	changed := "[models.default]\napi_key='new-synthetic'\n"
	if err := WritePrivate(path, []byte(original)); err != nil {
		t.Fatal(err)
	}
	backend := &MemoryBackend{OnCreate: func() {
		if err := WritePrivate(path, []byte(changed)); err != nil {
			t.Fatal(err)
		}
	}}
	store := &Store{Root: root, Backend: backend}
	if _, err := store.Configure(context.Background(), "secret-service"); err != nil {
		t.Fatal(err)
	}
	if err := MigrateOwned(context.Background(), store, path); !errors.Is(err, ErrConflict) {
		t.Fatal("concurrent edit was overwritten", err)
	}
	raw, err := ReadPrivate(path, false)
	if err != nil || string(raw) != changed {
		t.Fatal("source change was lost", err)
	}
}

func TestMigrationMovesOnlyKnownLiteralFieldsAndResumes(t *testing.T) {
	ctx := context.Background()
	backend := &MemoryBackend{}
	store := &Store{Root: t.TempDir(), Backend: backend}
	if _, err := store.Configure(ctx, "secret-service"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root, "agent.toml")
	source := "[models.default]\nmodel='test'\nbase_url='https://example.invalid'\napi_key='migration-test-secret'\n[transfer]\npassword='transfer-test-secret'\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateOwned(ctx, store, path); err != nil {
		t.Fatal(err)
	}
	data, _ := ReadPrivate(path, false)
	if strings.Contains(string(data), "migration-test-secret") || strings.Contains(string(data), "transfer-test-secret") {
		t.Fatal("literal remained")
	}
	if !strings.Contains(string(data), "api_key_ref") || !strings.Contains(string(data), "password_ref") {
		t.Fatal("missing source references")
	}
	count := len(backend.Values)
	if err := MigrateOwned(ctx, store, path); err != nil {
		t.Fatal(err)
	}
	if len(backend.Values) != count {
		t.Fatal("idempotent migration created duplicate secrets")
	}
}

func checkCredentialMarkerAbsent(t *testing.T, root string) {
	t.Helper()
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(data), "synthetic-credential-marker") {
				t.Error("secret persisted outside backend")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
