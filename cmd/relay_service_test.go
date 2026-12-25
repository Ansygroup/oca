// SPDX-License-Identifier: Apache-2.0
package cmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ansy/oca/internal/config"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/sandboxpkg"
)

func TestSyncSkipsSandboxesWithoutManagedRelay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := sandbox.NewStore(configPathSandboxes())
	for _, record := range []sandbox.Record{
		{ID: "unlinked", AgentRuntime: sandboxpkg.RuntimeNative},
		{ID: "lite", LinkedVM: "vm-lite", Lite: true},
		{ID: "codex", LinkedVM: "vm-codex", AgentRuntime: sandboxpkg.RuntimeCodex},
	} {
		if err := store.UpsertSandbox(record); err != nil {
			t.Fatal(err)
		}
		if err := restartSyncedRelay(t.Context(), record.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := restartSyncedRelay(t.Context(), "untracked"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents")); !os.IsNotExist(err) {
		t.Fatalf("unexpected managed service directory: %v", err)
	}
}

func TestRelayWatchIgnoresMCPChangesAndStopsOnlyDeletedSandbox(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	registry := config.MCPServersRegistryPath()
	if err := os.MkdirAll(filepath.Dir(registry), 0700); err != nil {
		t.Fatal(err)
	}
	store := sandbox.NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	ctxA, doneA := startTestRelayWatch(t, store, "a")
	ctxB, _ := startTestRelayWatch(t, store, "b")
	// A host registry edit must not cancel either sandbox's worker.
	if err := os.WriteFile(registry, []byte("servers: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctxA.Done():
		t.Fatal("registry edit stopped A")
	case <-ctxB.Done():
		t.Fatal("registry edit stopped B")
	case <-time.After(1200 * time.Millisecond):
	}
	if err := store.DeleteSandbox("a"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-doneA:
	case <-time.After(3 * time.Second):
		t.Fatal("deleted sandbox worker did not stop")
	}
	if ctxB.Err() != nil {
		t.Fatal("deleting A stopped B")
	}
}

func startTestRelayWatch(t *testing.T, store *sandbox.Store, id string) (context.Context, <-chan struct{}) {
	t.Helper()
	record := sandbox.Record{ID: id, OpenShellObjectID: "instance-" + id, LinkedVM: "vm-" + id}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go watchRelayLink(ctx, cancel, store, record, done)
	t.Cleanup(func() { cancel(); <-done })
	return ctx, done
}

func TestWorkerDistinguishesRegistryFailureFromRemovedSandbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sandboxes.yaml")
	store := sandbox.NewStore(path)
	if err := os.WriteFile(path, []byte("sandboxes: ["), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := relayWorkerRecord(store, "sandbox"); err == nil {
		t.Fatal("malformed registry treated as removed sandbox")
	}
	if err := os.WriteFile(path, []byte("sandboxes: []"), 0600); err != nil {
		t.Fatal(err)
	}
	record, err := relayWorkerRecord(store, "sandbox")
	if err != nil || record.ID != "" {
		t.Fatal(record, err)
	}
}
