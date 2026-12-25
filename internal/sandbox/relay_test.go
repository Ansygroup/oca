// SPDX-License-Identifier: Apache-2.0
package sandbox

import (
	"context"
	"path/filepath"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
	"ansy/oca/internal/vm"
)

func TestLinkReconcilesRelayAfterConfiguration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	machines := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := store.UpsertSandbox(Record{ID: "sandbox", AgentRuntime: sandboxpkg.RuntimeNative, OpenShellObjectID: "instance"}); err != nil {
		t.Fatal(err)
	}
	if err := machines.Upsert(vm.Record{ID: "vm", Address: "10.0.0.1", ServiceTransport: vm.ServiceTransportHTTPS}); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeRuntime{runResult: openshell.Result{Stdout: "base_host = \"10.0.0.1\"\nbase_host = \"services-vm\""}}
	linker := NewLinker(store, machines, runtime)
	var links []string
	linker.ReconcileRelay = func(_ context.Context, record Record) error {
		current, err := store.GetSandbox(record.ID)
		if err != nil {
			return err
		}
		if current.LinkedVM != record.LinkedVM {
			t.Fatal("relay started before link persisted")
		}
		links = append(links, record.LinkedVM)
		return nil
	}
	if _, err := linker.Link(t.Context(), "sandbox", "vm"); err != nil {
		t.Fatal(err)
	}
	if _, err := linker.EnsureLinkedForTask("sandbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := linker.Unlink(t.Context(), "sandbox"); err != nil {
		t.Fatal(err)
	}
	if len(links) != 3 || links[0] != "vm" || links[1] != "vm" || links[2] != "" {
		t.Fatal(links)
	}
}
func TestRelayPIDCannotOverwriteNewLink(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	before := Record{ID: "sandbox", OpenShellObjectID: "instance", LinkedVM: "old"}
	if err := store.UpsertSandbox(before); err != nil {
		t.Fatal(err)
	}
	after := before
	after.LinkedVM = "new"
	after.ActiveTaskID = "task"
	if err := store.UpsertSandbox(after); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRelayPID(before, 123); err == nil {
		t.Fatal("stale worker changed new link")
	}
	if err := store.SetRelayPID(after, 456); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetSandbox(after.ID)
	if err != nil || current.RelayPID != 456 || current.ActiveTaskID != "task" || current.LinkedVM != "new" {
		t.Fatal(current, err)
	}
}

func TestExitingWorkerDoesNotClearReplacementPID(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	old := Record{ID: "sandbox", OpenShellObjectID: "instance", LinkedVM: "vm", RelayPID: 123}
	current := old
	current.RelayPID = 456
	if err := store.UpsertSandbox(current); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRelayPID(old, 0); err != nil {
		t.Fatal(err)
	}
	result, err := store.GetSandbox(old.ID)
	if err != nil || result.RelayPID != 456 {
		t.Fatal(result, err)
	}
}
