// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/internal/credentials"
)

type testCredentialBackend struct {
	values        map[string][]byte
	locked        bool
	deleteBlocked bool
}

func (b *testCredentialBackend) Probe(context.Context) error {
	if b.locked {
		return credentials.ErrLocked
	}
	return nil
}
func (b *testCredentialBackend) Read(_ context.Context, ref string) ([]byte, error) {
	if b.locked {
		return nil, credentials.ErrLocked
	}
	v, ok := b.values[ref]
	if !ok {
		return nil, credentials.ErrMissing
	}
	return v, nil
}
func (b *testCredentialBackend) Create(_ context.Context, ref string, v []byte) error {
	if b.locked {
		return credentials.ErrLocked
	}
	if b.values == nil {
		b.values = map[string][]byte{}
	}
	b.values[ref] = append([]byte(nil), v...)
	return nil
}
func (b *testCredentialBackend) Delete(_ context.Context, ref string) error {
	if b.locked || b.deleteBlocked {
		return credentials.ErrLocked
	}
	delete(b.values, ref)
	return nil
}

func secureTestStore(t *testing.T) (*Store, *testCredentialBackend) {
	t.Helper()
	root := t.TempDir()
	backend := &testCredentialBackend{}
	store := NewFileStore(filepath.Join(root, "vms.yaml"))
	store.Secrets = &credentials.Store{Root: root, Backend: backend}
	if _, err := store.Secrets.Configure(context.Background(), "secret-service"); err != nil {
		t.Fatal(err)
	}
	return store, backend
}

func TestSecureStoreListsWhileLockedAndMergesDeferredCleanup(t *testing.T) {
	store, backend := secureTestStore(t)
	for _, id := range []string{"a", "b"} {
		if err := store.Upsert(Record{ID: id, DisplayName: id, Password: "synthetic-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := store.Load()
	if err != nil || len(listed) != 2 {
		t.Fatal(err)
	}
	for _, record := range listed {
		if record.Password != "" || record.CredentialRef == "" {
			t.Fatal("metadata contains secrets or lacks reference")
		}
	}
	backend.locked = true
	if _, err := store.Load(); err != nil {
		t.Fatal("metadata listing requires unlocked backend", err)
	}
	if _, err := store.Get("a"); !errors.Is(err, credentials.ErrLocked) {
		t.Fatal("credential consumer did not fail closed", err)
	}
	backend.locked = false
	backend.deleteBlocked = true
	if err := store.Save(listed[1:]); err == nil {
		t.Fatal("cleanup failure was hidden")
	}
	if err := store.Save(nil); err == nil {
		t.Fatal("second cleanup failure was hidden")
	}
	backend.deleteBlocked = false
	if err := store.Save(nil); err != nil {
		t.Fatal(err)
	}
	if len(backend.values) != 0 {
		t.Fatal("deferred credential deletion was lost")
	}
}

func TestSecureMetadataEditCannotEraseUnmigratedCredentials(t *testing.T) {
	store, _ := secureTestStore(t)
	legacy := "vms:\n  - id: legacy\n    display_name: legacy\n    password: preserve-original-secret\n"
	if err := os.WriteFile(store.path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := store.Load()
	if err != nil || len(listed) != 1 {
		t.Fatal(err)
	}
	if err := store.Save(listed); !errors.Is(err, ErrCredentialMigrationRequired) {
		t.Fatal("metadata update silently migrated legacy source", err)
	}
	raw, _ := os.ReadFile(store.path)
	if string(raw) != legacy {
		t.Fatal("legacy source changed on rejected save")
	}
	if err := store.MigrateCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(store.path)
	if strings.Contains(string(raw), "preserve-original-secret") {
		t.Fatal("legacy literal survived explicit migration")
	}
	resolved, err := store.Get("legacy")
	if err != nil || resolved.Password != "preserve-original-secret" {
		t.Fatal("migration changed credential", err)
	}
}
