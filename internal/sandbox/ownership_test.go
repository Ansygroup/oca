// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ansy/oca/internal/openshell"
)

func TestInstallationIDConcurrentFirstUseReturnsOnePersistentIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	const callers = 64
	start := make(chan struct{})
	values := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			value, err := InstallationID()
			values <- value
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(values)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("InstallationID() error = %v", err)
		}
	}
	persisted, err := ReadInstallationID()
	if err != nil {
		t.Fatalf("ReadInstallationID() error = %v", err)
	}
	if decoded, err := hex.DecodeString(persisted); err != nil || len(decoded) != 16 {
		t.Fatalf("persisted installation ID = %q, want 16-byte hex", persisted)
	}
	for value := range values {
		if value != persisted {
			t.Fatalf("concurrent InstallationID() = %q, persisted = %q", value, persisted)
		}
	}
}

type blockingOwnedRuntime struct {
	fakeReadyRuntime
	entered    chan struct{}
	release    <-chan struct{}
	objectJSON string
}

func (r *blockingOwnedRuntime) CreateSandboxOwnedWithEnv(_ context.Context, id, from string, env, labels map[string]string) (openshell.Result, error) {
	close(r.entered)
	<-r.release
	r.createID = id
	r.createFrom = from
	r.createEnv = cloneStringMap(env)
	r.objectJSON = fmt.Sprintf(`{"id":"object-1","name":%q,"workspace":"default","phase":"Ready","labels":{%q:%q,%q:%q}}`, id, ManagedByLabel, ManagedByValue, InstallationLabel, labels[InstallationLabel])
	return openshell.Result{Stdout: r.objectJSON}, nil
}
func (r *blockingOwnedRuntime) Run(_ context.Context, args ...string) (openshell.Result, error) {
	if len(args) > 0 && args[0] == "--workspace" {
		return openshell.Result{Stdout: r.objectJSON}, nil
	}
	return openshell.Result{Stdout: "Version: 1\n---\nversion: 1\nnetwork_policies: {}\n"}, nil
}

func TestCreateManagedPersistsCreatingIntentBeforeWaitingForReady(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	entered := make(chan struct{})
	release := make(chan struct{})
	rt := &blockingOwnedRuntime{entered: entered, release: release}
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	m := NewManager(store, rt, fakePackages{}, nil)
	m.IDGenerator = func() string { return "sbx-ready" }
	m.Now = func() time.Time { return time.Unix(1, 0).UTC() }
	done := make(chan error, 1)
	go func() { _, err := m.CreateManaged(t.Context(), CreateOptions{}); done <- err }()
	<-entered
	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records before create returned Ready = %#v, want one creation intent", records)
	}
	intent := records[0]
	if intent.ID != "sbx-ready" || intent.State != "creating" || intent.OpenShellObjectID != "" || intent.Workspace != "default" || intent.GatewayName != "local" || intent.GatewayEndpoint == "" || intent.InstallationID == "" {
		t.Fatalf("creation intent = %#v", intent)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	record, err := store.GetSandbox("sbx-ready")
	if err != nil {
		t.Fatal(err)
	}
	if record.OpenShellObjectID != "object-1" || record.Workspace != "default" || record.GatewayName != "local" || record.InstallationID == "" || record.State != "ready" {
		t.Fatalf("record = %#v", record)
	}
}
