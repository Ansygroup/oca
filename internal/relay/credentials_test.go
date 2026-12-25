// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/internal/credentials"
)

func init() {
	SetCredentialStorageForTesting(false)
}

type keyBackend struct {
	values map[string][]byte
	err    error
}

func (b *keyBackend) Read(_ context.Context, ref string) ([]byte, error) {
	if b.err != nil {
		return nil, b.err
	}
	if value, ok := b.values[ref]; ok {
		return value, nil
	}
	return nil, credentials.ErrMissing
}
func (b *keyBackend) Create(_ context.Context, ref string, value []byte) error {
	if b.err != nil {
		return b.err
	}
	b.values[ref] = bytes.Clone(value)
	return nil
}
func (b *keyBackend) Delete(_ context.Context, ref string) error {
	if b.err != nil {
		return b.err
	}
	delete(b.values, ref)
	return nil
}
func (b *keyBackend) Probe(context.Context) error { return b.err }

func setupKeyStore(t *testing.T) (*credentials.Store, *keyBackend, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := &keyBackend{values: map[string][]byte{}}
	store := &credentials.Store{Root: root, Backend: backend}
	if _, err := store.Configure(t.Context(), "secret-service"); err != nil {
		t.Fatal(err)
	}
	previous := credentialStore
	credentialStore = func() *credentials.Store { return store }
	t.Cleanup(func() { credentialStore = previous })
	t.Cleanup(SetCredentialStorageForTesting(true))
	directory := filepath.Join(root, "mcp", "relay-control")
	if err := PrivateDir(directory); err != nil {
		t.Fatal(err)
	}
	return store, backend, directory
}

func TestOSBackedKeyCreationRestorationAndRetirement(t *testing.T) {
	_, backend, directory := setupKeyStore(t)
	key, err := LoadKey(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ReadPrivate(filepath.Join(directory, "key"))
	if err != nil || !strings.HasPrefix(string(data), credentials.KeyReferencePrefix) || bytes.Contains(data, []byte(base64.URLEncoding.EncodeToString(key))) {
		t.Fatalf("key file must contain only its reference: %v", err)
	}
	loaded, err := LoadKey(t.Context(), directory)
	if err != nil || !bytes.Equal(loaded, key) {
		t.Fatalf("key identity changed on reopening: %v", err)
	}
	if err := RetireKey(t.Context(), directory); err != nil {
		t.Fatal(err)
	}
	if len(backend.values) != 0 {
		t.Fatal("retired key remains in backend")
	}
	if _, err := os.Lstat(filepath.Join(directory, "key")); !os.IsNotExist(err) {
		t.Fatal("retired key reference remains on disk")
	}
	replacement, err := LoadKey(t.Context(), directory)
	if err != nil || bytes.Equal(replacement, key) {
		t.Fatalf("new key generation was not created: %v", err)
	}
}

func TestOSBackedKeyMigrationPreservesPythonFernetRecords(t *testing.T) {
	store, _, directory := setupKeyStore(t)
	fixture := pythonVectors(t)
	path := filepath.Join(directory, "key")
	original := []byte(Text(fixture["fernet_key"]))
	if err := AtomicPrivate(path, original); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(t.Context(), directory); err == nil || !strings.Contains(err.Error(), "explicit migration") {
		t.Fatalf("legacy key did not require migration: %v", err)
	}
	if err := credentials.MigrateKeyFile(t.Context(), store, path, "mcp-key", true); err != nil {
		t.Fatal(err)
	}
	key, err := LoadKey(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := Unseal(key, []byte(Text(fixture["encrypted_record"])))
	if err != nil {
		t.Fatal(err)
	}
	record, err := Decode(plaintext)
	if err != nil || !Equal(record, fixture["record"]) {
		t.Fatal("migration changed the encrypted ledger identity")
	}
}

func TestLockedKeyBackendNeverCreatesPlaintextFallback(t *testing.T) {
	_, backend, directory := setupKeyStore(t)
	backend.err = credentials.ErrLocked
	if _, err := LoadKey(t.Context(), directory); !errors.Is(err, credentials.ErrLocked) {
		t.Fatalf("locked backend returned %v", err)
	}
	if _, err := os.Lstat(filepath.Join(directory, "key")); !os.IsNotExist(err) {
		t.Fatal("failed backend write left a key file")
	}
}
