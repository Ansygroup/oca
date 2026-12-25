// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package operationjournal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testPayload struct {
	Name string `yaml:"name"`
}

func TestStoreCreateLoadUpdateAndRemove(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "operations"))
	record, err := NewRecord("openshell-gateway", strings.Repeat("a", 64), "destroy", "state", testPayload{Name: "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(record); err != nil {
		t.Fatal(err)
	}
	path, err := store.Path(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertJournalPermissions(t, path)
	loaded := assertJournalRecordLoads(t, store, record)
	loaded.Phase = "cleanup"
	loaded.UpdatedAt = loaded.UpdatedAt.Add(time.Second)
	if err := store.Update(loaded, loaded.OperationID); err != nil {
		t.Fatal(err)
	}
	updated, err := store.Load(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Phase != "cleanup" {
		t.Fatalf("updated phase = %q", updated.Phase)
	}
	if err := store.Remove(record.Resource.Kind, record.Resource.ID, record.OperationID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record still exists: %v", err)
	}
}

func assertJournalPermissions(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("record mode = %#o, want 0600", got)
	}
	if got := info.Mode().Perm(); got&0o077 != 0 {
		t.Fatalf("record mode is too broad: %#o", got)
	}
	directoryInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := directoryInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("journal directory mode = %#o, want 0700", got)
	}
}

func assertJournalRecordLoads(t *testing.T, store Store, record Record) Record {
	t.Helper()
	loaded, err := store.Load(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	var payload testPayload
	if err := loaded.DecodePayload(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Name != "gateway" || loaded.OperationID != record.OperationID {
		t.Fatalf("loaded record = %+v, payload = %+v", loaded, payload)
	}
	return loaded
}

func TestStoreRejectsConflictsAndOperationIDChanges(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "operations"))
	record, err := NewRecord("gateway", "managed", "destroy", "state", testPayload{Name: "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(record); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(record); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("duplicate create error = %v", err)
	}
	other, err := NewRecord("gateway", "managed", "destroy", "state", testPayload{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	other.CreatedAt = record.CreatedAt
	other.UpdatedAt = record.UpdatedAt
	if err := store.Update(other, record.OperationID); err == nil || !strings.Contains(err.Error(), "operation ID changed") {
		t.Fatalf("conflicting update error = %v", err)
	}
	if err := store.Remove(record.Resource.Kind, record.Resource.ID, other.OperationID); err == nil || !strings.Contains(err.Error(), "operation ID changed") {
		t.Fatalf("conflicting removal error = %v", err)
	}
}

func TestStoreRejectsUnsafeResourcePaths(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "operations"))
	for _, test := range []struct {
		kind string
		id   string
	}{
		{kind: "../gateway", id: "managed"},
		{kind: "gateway", id: "../managed"},
		{kind: "gateway", id: "/absolute"},
		{kind: ".", id: "managed"},
		{kind: "gateway", id: ".."},
	} {
		if _, err := store.Path(test.kind, test.id); err == nil {
			t.Fatalf("Path(%q, %q) accepted unsafe component", test.kind, test.id)
		}
	}
}

func TestStoreStrictlyRejectsUnknownRecordAndPayloadFields(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "operations"))
	record, err := NewRecord("gateway", "managed", "destroy", "state", testPayload{Name: "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(record); err != nil {
		t.Fatal(err)
	}
	path, err := store.Path(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte("unknown_field: true\n")...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(record.Resource.Kind, record.Resource.ID); err == nil || !strings.Contains(err.Error(), "field unknown_field") {
		t.Fatalf("unknown record field error = %v", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	record, err = NewRecord("gateway", "managed", "destroy", "state", map[string]any{"name": "gateway", "unknown": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(record); err != nil {
		t.Fatal(err)
	}
	var payload testPayload
	loaded, err := store.Load(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.DecodePayload(&payload); err == nil || !strings.Contains(err.Error(), "field unknown") {
		t.Fatalf("unknown payload field error = %v", err)
	}
}

func TestStoreRejectsOverlyBroadRecordPermissions(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "operations"))
	record, err := NewRecord("gateway", "managed", "destroy", "state", testPayload{Name: "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(record); err != nil {
		t.Fatal(err)
	}
	path, err := store.Path(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(record.Resource.Kind, record.Resource.ID); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("broad-permission error = %v", err)
	}
}
