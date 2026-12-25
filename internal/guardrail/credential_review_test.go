// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guardrail

import (
	"context"
	"errors"
	"ansy/oca/internal/credentials"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type guardrailBackend struct{ value []byte }

func (*guardrailBackend) Probe(ctx context.Context) error { return ctx.Err() }
func (b *guardrailBackend) Create(ctx context.Context, _ string, value []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	b.value = append([]byte(nil), value...)
	return nil
}
func (b *guardrailBackend) Read(ctx context.Context, _ string) ([]byte, error) {
	return b.value, ctx.Err()
}
func (*guardrailBackend) Delete(ctx context.Context, _ string) error { return ctx.Err() }

func TestSecureGuardrailArguments(t *testing.T) {
	args := []string{"run", "--env", "NVIDIA_API_KEY", "--name", containerName, imageName, "server", "--port", "8000"}
	got := secureGuardrailArguments(args, "/run/user/1000/key")
	image := slices.Index(got, imageName)
	if image < 1 || got[image+1] != "-c" || slices.Index(got, "--entrypoint") > image {
		t.Fatal("invalid image/entrypoint ordering", got)
	}
	if !reflect.DeepEqual(got[image+3:], []string{"server", "--port", "8000"}) {
		t.Fatal("application arguments lost", got)
	}
	if slices.Contains(got, "NVIDIA_API_KEY") || strings.Contains(strings.Join(got, " "), "synthetic-secret-value") {
		t.Fatal("secret in arguments")
	}
	if !slices.Contains(got, "type=bind,src=/run/user/1000/key,dst=/run/noca-api-key,readonly") {
		t.Fatal("read-only runtime mount missing")
	}
}

func TestGuardrailStoreReferenceAndCancellation(t *testing.T) {
	t.Cleanup(SetCredentialStorageForTesting(true))
	store := &credentials.Store{Root: t.TempDir(), Backend: &guardrailBackend{}}
	manager := Manager{Root: filepath.Join(store.Root, "guardrails"), Secrets: store}
	ref, err := manager.SaveKey(context.Background(), strings.NewReader("saved-key\n"))
	if err != nil || !credentials.ValidReference(ref) {
		t.Fatal("reference not returned", err)
	}
	cfg := DefaultConfig()
	cfg.CredentialSource, cfg.CredentialRef = "store", ref
	value, err := manager.apiKey(context.Background(), cfg)
	if err != nil || value != "saved-key" {
		t.Fatal("stored key not loaded", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.apiKey(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal("read cancellation lost", err)
	}
	if _, err := manager.SaveKey(ctx, strings.NewReader("new-key")); !errors.Is(err, context.Canceled) {
		t.Fatal("write cancellation lost", err)
	}
}

func TestGuardrailLegacySaveIgnoresStaleReference(t *testing.T) {
	t.Cleanup(SetCredentialStorageForTesting(false))
	manager := Manager{Root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(manager.Root, "api-key-ref"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := manager.SaveKey(context.Background(), strings.NewReader("legacy-key"))
	if err != nil || ref != "" {
		t.Fatal("legacy save returned a store reference", err)
	}
}

func TestFailedGuardrailStartReleasesOnlyUnusedRuntimeKey(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("memory-backed runtime requires Linux")
	}
	root, err := os.MkdirTemp("/dev/shm", "guardrail-release-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("XDG_RUNTIME_DIR", root)
	statePath := installFakeDocker(t)
	for _, tt := range []struct {
		name, state string
		release     bool
	}{
		{"absent", `{}`, true},
		{"stopped-owned", `{"present":true,"name":"noca-guardrail","label":"guardrails","tag":"noca/guardrails:0.24.1-py3.12"}`, true},
		{"running", `{"present":true,"running":true,"name":"noca-guardrail","label":"guardrails","tag":"noca/guardrails:0.24.1-py3.12"}`, false},
		{"foreign", `{"present":true,"name":"noca-guardrail","label":"someone-else"}`, false},
		{"inspect-failed", `invalid-json`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(statePath, []byte(tt.state), 0o600); err != nil {
				t.Fatal(err)
			}
			file, err := credentials.Materialize("guardrail-api-key", []byte("synthetic-secret-value"))
			if err != nil {
				t.Fatal(err)
			}
			releaseFailedRuntimeCredential(true, false)
			_, err = os.Stat(file)
			if os.IsNotExist(err) != tt.release {
				t.Fatal("incorrect runtime key release", err)
			}
		})
	}
}

func TestGuardrailRequiresMigrationBeforeReplacingLegacyKey(t *testing.T) {
	t.Cleanup(SetCredentialStorageForTesting(true))
	backend := &guardrailBackend{}
	store := &credentials.Store{Root: t.TempDir(), Backend: backend}
	manager := Manager{Root: filepath.Join(store.Root, "guardrails"), Secrets: store}
	if err := credentials.WritePrivate(manager.keyPath(), []byte("legacy-key")); err != nil {
		t.Fatal(err)
	}
	ref, err := manager.SaveKey(context.Background(), strings.NewReader("replacement-key"))
	if !errors.Is(err, ErrCredentialMigrationRequired) || ref != "" {
		t.Fatal("legacy transition was not blocked", err)
	}
	if len(backend.value) != 0 {
		t.Fatal("created replacement before migration")
	}
	if value, err := os.ReadFile(manager.keyPath()); err != nil || string(value) != "legacy-key" {
		t.Fatal("legacy key lost before configuration commit", err)
	}
	if _, err := os.Stat(filepath.Join(manager.Root, "api-key-ref")); !os.IsNotExist(err) {
		t.Fatal("replacement reference persisted", err)
	}
	assertGuardrailMigrationAllowsReplacement(t, manager, store)
}

func assertGuardrailMigrationAllowsReplacement(t *testing.T, manager Manager, store *credentials.Store) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.CredentialSource = "file"
	if err := Save(manager.configPath(), cfg); err != nil {
		t.Fatal(err)
	}
	if err := credentials.MigrateOwned(context.Background(), store, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manager.keyPath()); !os.IsNotExist(err) {
		t.Fatal("migration retained plaintext key", err)
	}
	migrated, err := Load(manager.configPath())
	if err != nil || migrated.CredentialSource != "store" {
		t.Fatal("migration did not commit store configuration", err)
	}
	ref, err := manager.SaveKey(context.Background(), strings.NewReader("replacement-key"))
	if err != nil || !credentials.ValidReference(ref) {
		t.Fatal("replacement after migration failed", err)
	}
}
