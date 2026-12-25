// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
	"github.com/gofrs/flock"
)

func TestStoreRoundTrip(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	now := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)

	record := Record{
		ID:                 "sbx_123",
		Mode:               "managed",
		CreatedAt:          now,
		UpdatedAt:          now,
		NOCAVersion:        "dev",
		OpenShellVersion:   "v0.0.25",
		SandboxPackage:     "noca-ubuntu-24.04",
		SandboxPackageHash: "abc",
		HostPlatform:       "darwin-arm64",
		State:              "created",
		LastRefreshAt:      now,
		LinkedVM:           "vm-alpha",
		LinkedVMHost:       "10.0.0.10",
		ParserEnabled:      true,
		Lite:               true,
	}

	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	got, err := store.GetSandbox("sbx_123")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}

	if !reflect.DeepEqual(got, record) {
		t.Fatalf("got record %#v, want %#v", got, record)
	}

	if err := store.DeleteSandbox("sbx_123"); err != nil {
		t.Fatalf("DeleteSandbox() error = %v", err)
	}

	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatalf("ListSandboxes() error = %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("expected no records after delete, got %d", len(records))
	}
}

func TestConcurrentSandboxClaimsEnforceOneSandboxPerVM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sandboxes.yaml")
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []string{"sandbox-a", "sandbox-b"} {
		go func() {
			<-start
			results <- NewStore(path).UpsertSandbox(Record{ID: id, LinkedVM: "shared-vm"})
		}()
	}
	close(start)
	successes := 0
	for range 2 {
		err := <-results
		if err == nil {
			successes++
		} else if !strings.Contains(err.Error(), "already linked") {
			t.Fatal(err)
		}
	}
	records, err := NewStore(path).ListSandboxes()
	if err != nil || successes != 1 || len(records) != 1 {
		t.Fatalf("claims: successes=%d, records=%v, error=%v", successes, records, err)
	}
}

func TestStoreConcurrentUpsertsPreserveEveryRecord(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	const count = 64

	start := make(chan struct{})
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- store.UpsertSandbox(Record{ID: fmt.Sprintf("sbx-%02d", i)})
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("UpsertSandbox() error = %v", err)
		}
	}

	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatalf("ListSandboxes() error = %v", err)
	}
	if len(records) != count {
		t.Fatalf("len(records) = %d, want %d", len(records), count)
	}
	seen := make(map[string]bool, count)
	for _, record := range records {
		seen[record.ID] = true
	}
	for i := range count {
		if !seen[fmt.Sprintf("sbx-%02d", i)] {
			t.Fatalf("record sbx-%02d was lost", i)
		}
	}
}

func TestStoreConcurrentUpsertAndDeletePreserveBothMutations(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.SaveRegistry([]Record{{ID: "delete-me"}, {ID: "keep-me"}}); err != nil {
		t.Fatalf("SaveRegistry() error = %v", err)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		<-start
		errs <- store.UpsertSandbox(Record{ID: "new-record"})
	}()
	go func() {
		<-start
		errs <- store.DeleteSandbox("delete-me")
	}()
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent mutation error = %v", err)
		}
	}

	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatalf("ListSandboxes() error = %v", err)
	}
	got := make(map[string]bool, len(records))
	for _, record := range records {
		got[record.ID] = true
	}
	if got["delete-me"] || !got["keep-me"] || !got["new-record"] {
		t.Fatalf("records = %#v, want deletion and addition both retained", records)
	}
}

func TestStoreInstancesForSamePathSerializeInProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sandboxes.yaml")
	first := NewStore(path)
	second := NewStore(path)
	release := make(chan struct{})
	firstEntered := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- first.withRegistryLock(func() error {
			close(firstEntered)
			<-release
			return nil
		})
	}()
	<-firstEntered

	secondEntered := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- second.withRegistryLock(func() error {
			close(secondEntered)
			return nil
		})
	}()
	select {
	case <-secondEntered:
		t.Fatal("second store entered while the first held the path gate")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-secondEntered:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("second store did not enter after the first released the path gate")
	}
	if err := <-firstDone; err != nil {
		t.Fatalf("first lock error = %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second lock error = %v", err)
	}
}

func TestStoreMutationTimesOutWhenRegistryLockHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sandboxes.yaml")
	store := NewStore(path)
	if err := store.UpsertSandbox(Record{ID: "existing"}); err != nil {
		t.Fatalf("initial UpsertSandbox() error = %v", err)
	}

	held := flock.New(path+".lock", flock.SetPermissions(0o600))
	locked, err := held.TryLock()
	if err != nil || !locked {
		t.Fatalf("TryLock() = %v, %v", locked, err)
	}
	defer func() { _ = held.Unlock() }()

	previousTimeout, previousPoll := sandboxRegistryLockAcquireTimeout, sandboxRegistryLockPollInterval
	sandboxRegistryLockAcquireTimeout = 50 * time.Millisecond
	sandboxRegistryLockPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		sandboxRegistryLockAcquireTimeout = previousTimeout
		sandboxRegistryLockPollInterval = previousPoll
	})

	err = store.UpsertSandbox(Record{ID: "lost"})
	if err == nil || !strings.Contains(err.Error(), "acquire sandbox registry lock: timed out after 50ms") {
		t.Fatalf("UpsertSandbox() error = %v, want lock timeout", err)
	}
	records, loadErr := store.ListSandboxes()
	if loadErr != nil {
		t.Fatalf("ListSandboxes() error = %v", loadErr)
	}
	if len(records) != 1 || records[0].ID != "existing" {
		t.Fatalf("records = %#v, want unchanged registry", records)
	}
}

func TestStoreMutationIgnoresLeftoverUnlockedLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sandboxes.yaml")
	if err := os.WriteFile(path+".lock", []byte("leftover"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	store := NewStore(path)
	if err := store.UpsertSandbox(Record{ID: "saved"}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}
	if _, err := store.GetSandbox("saved"); err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
}

func TestRecordManagedGatewayWorkspace(t *testing.T) {
	tests := []struct {
		name      string
		record    Record
		workspace string
		wantErr   string
	}{
		{name: "legacy unbound defaults", record: Record{ID: "legacy"}, workspace: "default"},
		{name: "legacy unbound workspace", record: Record{ID: "legacy", Workspace: "other"}, workspace: "other"},
		{name: "exact", record: Record{ID: "exact", GatewayName: "noca-owned", GatewayEndpoint: "https://127.0.0.1:18080", Workspace: "other"}, workspace: "other"},
		{name: "incomplete", record: Record{ID: "incomplete", GatewayName: "noca-owned"}, wantErr: "incomplete gateway binding"},
		{name: "mismatch", record: Record{ID: "mismatch", GatewayName: "external", GatewayEndpoint: "https://external"}, wantErr: "does not match"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			workspace, err := tc.record.ManagedGatewayWorkspace("noca-owned", "https://127.0.0.1:18080")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || workspace != tc.workspace {
				t.Fatalf("workspace = %q, error = %v, want %q", workspace, err, tc.workspace)
			}
		})
	}
}

func TestManagerCreateManagedInvokesOpenShellWithNameAndFrom(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			SandboxPackage:   "noca-ubuntu-24.04",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_fixed" }
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}

	wantArgs := []string{"sandbox", "create", "--name", "sbx_fixed", "--from", "/tmp/noca-ubuntu-24.04/Dockerfile", "--policy", "/tmp/noca-ubuntu-24.04/policy.yaml"}
	if !reflect.DeepEqual(runtime.runArgs[0], wantArgs) {
		t.Fatalf("run args = %#v, want %#v", runtime.runArgs[0], wantArgs)
	}
	if view.Record.ID != "sbx_fixed" {
		t.Fatalf("record ID = %q", view.Record.ID)
	}
}

func TestManagerCreateManagedRetriesWhenGeneratedNameAlreadyExists(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	existing := Record{ID: "sbx_taken"}
	if err := store.UpsertSandbox(existing); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			SandboxPackage:   "noca-ubuntu-24.04",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	ids := []string{"sbx_taken", "sbx_fresh"}
	manager.IDGenerator = func() string {
		id := ids[0]
		ids = ids[1:]
		return id
	}
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}

	if view.Record.ID != "sbx_fresh" {
		t.Fatalf("record ID = %q, want sbx_fresh", view.Record.ID)
	}

	wantArgs := []string{"sandbox", "create", "--name", "sbx_fresh", "--from", "/tmp/noca-ubuntu-24.04/Dockerfile", "--policy", "/tmp/noca-ubuntu-24.04/policy.yaml"}
	if !reflect.DeepEqual(runtime.runArgs[0], wantArgs) {
		t.Fatalf("run args = %#v, want %#v", runtime.runArgs[0], wantArgs)
	}
}

func TestAllocateIDUsesValidatedRequestedNameWithoutGenerating(t *testing.T) {
	manager := &Manager{
		Store: NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml")),
		IDGenerator: func() string {
			t.Fatal("IDGenerator called for an explicit sandbox name")
			return ""
		},
	}

	got, err := manager.allocateID("  lucid-forge  ")
	if err != nil {
		t.Fatalf("allocateID() error = %v", err)
	}
	if got != "lucid-forge" {
		t.Fatalf("allocateID() = %q, want lucid-forge", got)
	}
}

func TestAllocateIDRejectsInvalidRequestedNames(t *testing.T) {
	manager := &Manager{Store: NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))}
	tests := []string{
		"Uppercase",
		"has_underscore",
		"-leading",
		"trailing-",
		"name-that-is-too-long",
	}
	for _, name := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := manager.allocateID(name); err == nil {
				t.Fatalf("allocateID(%q) error = nil", name)
			}
		})
	}
}

func TestAllocateIDRejectsRequestedNameInRegistry(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.UpsertSandbox(Record{ID: "lucid-forge"}); err != nil {
		t.Fatal(err)
	}
	manager := &Manager{Store: store}

	_, err := manager.allocateID("lucid-forge")
	if err == nil || !strings.Contains(err.Error(), "already exists in the local registry") {
		t.Fatalf("allocateID() error = %v, want duplicate-name error", err)
	}
}

func TestAllocateIDRejectsOverlongNameBeforeOpenShellMutation(t *testing.T) {
	manager := &Manager{
		Store:       NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml")),
		IDGenerator: func() string { return "name-that-is-far-too-long" },
	}
	_, err := manager.allocateID("")
	if err == nil || !strings.Contains(err.Error(), "exceeds OpenShell maximum length 19") {
		t.Fatalf("allocateID() error = %v", err)
	}
}

func TestManagerCreateManagedUsesReadyAwareCreateWhenAvailable(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				NOCAVersion:      "dev",
				OpenShellVersion: "v0.0.25",
				SandboxPackage:   "noca-ubuntu-24.04",
				Assets: map[string]openshell.Asset{
					"darwin-arm64": {Platform: "darwin-arm64"},
				},
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_managed" }
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}

	if view.Record.ID != "sbx_managed" {
		t.Fatalf("record ID = %q", view.Record.ID)
	}
	if runtime.createID != "sbx_managed" {
		t.Fatalf("createID = %q, want sbx_managed", runtime.createID)
	}
	if runtime.createFrom != "/tmp/noca-ubuntu-24.04" {
		t.Fatalf("createFrom = %q", runtime.createFrom)
	}
	for _, args := range runtime.runArgs {
		if len(args) >= 2 && args[0] == "sandbox" && args[1] == "create" {
			t.Fatalf("expected ready-aware create path, got sandbox create via Run(): %#v", runtime.runArgs)
		}
	}
}

func TestManagerCreateManagedPassesRegistryDockerConfigToOpenShell(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	dockerConfigDir := filepath.Join(t.TempDir(), "docker-auth")
	if err := os.MkdirAll(dockerConfigDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				SandboxPackage: "noca-ubuntu-24.04",
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_registry" }
	manager.RegistryPreparer = fakeRegistryPreparer{
		session: sandboxpkg.RegistrySession{DockerConfigDir: dockerConfigDir},
	}

	if _, err := manager.CreateManaged(context.Background(), CreateOptions{}); err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if runtime.createEnv["DOCKER_CONFIG"] != dockerConfigDir {
		t.Fatalf("create env = %#v, want DOCKER_CONFIG %q", runtime.createEnv, dockerConfigDir)
	}
	if _, err := os.Stat(dockerConfigDir); !os.IsNotExist(err) {
		t.Fatalf("docker config dir should be cleaned up, stat err = %v", err)
	}
}

func TestManagerCreateManagedWithCodexUsesCodexBaseImageAndPreparesRegistry(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				SandboxPackage: "noca-ubuntu-24.04",
			},
		},
	}
	var packageConfigs []sandboxpkg.PackageConfig
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
		configs: &packageConfigs,
	}
	var prepareCalls int
	var preparedImages []string
	var preparedPolicies []sandboxpkg.PullPolicy
	registry := fakeRegistryPreparer{
		prepareCalls:     &prepareCalls,
		preparedImages:   &preparedImages,
		preparedPolicies: &preparedPolicies,
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_codex" }
	manager.RegistryPreparer = registry

	view, err := manager.CreateManaged(context.Background(), CreateOptions{Codex: true})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if len(packageConfigs) != 1 {
		t.Fatalf("package configs = %#v, want one", packageConfigs)
	}
	if packageConfigs[0].BaseImage != sandboxpkg.CodexSandboxBaseImage {
		t.Fatalf("BaseImage = %q, want %q", packageConfigs[0].BaseImage, sandboxpkg.CodexSandboxBaseImage)
	}
	if prepareCalls != 1 {
		t.Fatalf("PrepareRegistryForImage calls = %d, want 1", prepareCalls)
	}
	if !reflect.DeepEqual(preparedImages, []string{sandboxpkg.CodexSandboxBaseImage}) {
		t.Fatalf("prepared images = %#v", preparedImages)
	}
	if !reflect.DeepEqual(preparedPolicies, []sandboxpkg.PullPolicy{""}) {
		t.Fatalf("prepared policies = %#v, want automatic policy", preparedPolicies)
	}
	if view.Record.SandboxPackage != "noca-ubuntu-24.04" {
		t.Fatalf("SandboxPackage = %q, want default package name", view.Record.SandboxPackage)
	}
	if view.Record.AgentRuntime != "codex" {
		t.Fatalf("AgentRuntime = %q, want codex", view.Record.AgentRuntime)
	}
}

func TestManagerCreateManagedOnAWSUsesLocalImageAndSkipsRegistry(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				SandboxPackage: "noca-ubuntu-24.04",
			},
		},
	}
	var packageConfigs []sandboxpkg.PackageConfig
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
		configs: &packageConfigs,
	}
	var prepareCalls int

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_aws" }
	manager.RegistryPreparer = fakeRegistryPreparer{prepareCalls: &prepareCalls}

	view, err := manager.CreateManaged(context.Background(), CreateOptions{
		AWS:     true,
		Codex:   true,
		BaseTag: "ignored-in-aws-mode",
	})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if len(packageConfigs) != 1 {
		t.Fatalf("package configs = %#v, want one", packageConfigs)
	}
	if packageConfigs[0].BaseImage != sandboxpkg.CodexSandboxBaseImage {
		t.Fatalf("BaseImage = %q, want %q", packageConfigs[0].BaseImage, sandboxpkg.CodexSandboxBaseImage)
	}
	if prepareCalls != 0 {
		t.Fatalf("PrepareRegistryForImage calls = %d, want 0", prepareCalls)
	}
	if len(runtime.createEnv) != 0 {
		t.Fatalf("OpenShell create env = %#v, want no temporary Docker auth config", runtime.createEnv)
	}
	if view.Record.SandboxBaseImage != sandboxpkg.CodexSandboxBaseImage {
		t.Fatalf("SandboxBaseImage = %q, want %q", view.Record.SandboxBaseImage, sandboxpkg.CodexSandboxBaseImage)
	}
}

func TestManagerCreateManagedWithBaseTagUsesTaggedBaseImageAndPreparesRegistry(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				SandboxPackage: "noca-ubuntu-24.04",
			},
		},
	}
	var packageConfigs []sandboxpkg.PackageConfig
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
		configs: &packageConfigs,
	}
	var preparedImages []string
	var preparedPolicies []sandboxpkg.PullPolicy
	registry := fakeRegistryPreparer{preparedImages: &preparedImages, preparedPolicies: &preparedPolicies}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_base_tag" }
	manager.RegistryPreparer = registry

	_, err := manager.CreateManaged(context.Background(), CreateOptions{BaseTag: "v0.0.1", PullPolicy: sandboxpkg.PullPolicyAlways})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	wantImage := sandboxpkg.DefaultAgentImageRepo + ":v0.0.1"
	if len(packageConfigs) != 1 {
		t.Fatalf("package configs = %#v, want one", packageConfigs)
	}
	if packageConfigs[0].BaseImage != wantImage {
		t.Fatalf("BaseImage = %q, want %q", packageConfigs[0].BaseImage, wantImage)
	}
	if !reflect.DeepEqual(preparedImages, []string{wantImage}) {
		t.Fatalf("prepared images = %#v, want %q", preparedImages, wantImage)
	}
	if !reflect.DeepEqual(preparedPolicies, []sandboxpkg.PullPolicy{sandboxpkg.PullPolicyAlways}) {
		t.Fatalf("prepared policies = %#v, want always", preparedPolicies)
	}
	record, getErr := store.GetSandbox("sbx_base_tag")
	if getErr != nil {
		t.Fatalf("GetSandbox() error = %v", getErr)
	}
	if record.SandboxBaseImage != wantImage {
		t.Fatalf("SandboxBaseImage = %q, want %q", record.SandboxBaseImage, wantImage)
	}
}

func TestManagerCreateManagedRegistryFailureStopsBeforeOpenShellAndMetadata(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_registry_fail" }
	manager.RegistryPreparer = fakeRegistryPreparer{err: errors.New("docker pull image: denied")}

	_, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "docker pull image") {
		t.Fatalf("CreateManaged() error = %v, want registry failure", err)
	}
	if runtime.createID != "" || len(runtime.runArgs) != 0 {
		t.Fatalf("runtime was called: createID=%q runArgs=%#v", runtime.createID, runtime.runArgs)
	}
	if _, getErr := store.GetSandbox("sbx_registry_fail"); getErr == nil {
		t.Fatal("sandbox metadata was written despite registry failure")
	}
}

func TestManagerCreateManagedPersistsManagedMetadata(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			SandboxPackage:   "noca-ubuntu-24.04",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_managed" }
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}

	if view.Record.ID != "sbx_managed" || view.Record.Mode != "managed" {
		t.Fatalf("record = %#v", view.Record)
	}
}

func TestManagerCreateManagedWithParserPersistsAndRewritesConfig(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			SandboxPackage:   "noca-ubuntu-24.04",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
		runFunc: func(args ...string) (openshell.Result, error) {
			if len(args) >= 2 && args[0] == "sandbox" && args[1] == "create" {
				return fakeCreatedSandboxResult("sbx_parser"), nil
			}
			return openshell.Result{Stdout: "enabled = true\n"}, nil
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_parser" }
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{Parser: true})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if !view.Record.ParserEnabled {
		t.Fatalf("ParserEnabled = false, want true")
	}
	got, err := store.GetSandbox("sbx_parser")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
	if !got.ParserEnabled {
		t.Fatalf("stored ParserEnabled = false, want true")
	}
	var parserArgs string
	for _, args := range runtime.runArgs {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "[parser]") {
			parserArgs = joined
		}
	}
	if parserArgs == "" {
		t.Fatalf("runtime calls missing parser rewrite: %#v", runtime.runArgs)
	}
	if !strings.Contains(parserArgs, "enabled") {
		t.Fatalf("parser rewrite args = %q", parserArgs)
	}
}

func TestManagerCreateManagedSynchronizesLocalMCPPolicyAndDiscovery(t *testing.T) {
	writeLocalMCPRegistry(t, validLocalMCPRegistryYAML())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	var syncStages []string
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				NOCAVersion:      "dev",
				OpenShellVersion: "v0.0.25",
				SandboxPackage:   "noca-ubuntu-24.04",
				Assets: map[string]openshell.Asset{
					"darwin-arm64": {Platform: "darwin-arm64"},
				},
			},
			runFunc: func(args ...string) (openshell.Result, error) {
				switch {
				case reflect.DeepEqual(args, []string{"policy", "get", "sbx_fixed", "--base"}):
					syncStages = append(syncStages, "policy read")
					return policyCommandOutput("version: 1\nnetwork_policies: {}\n"), nil
				case reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", "sbx_fixed", "--no-tty", "--timeout", "20", "--", "python3", "-c", testLocalMCPResolveScript}):
					syncStages = append(syncStages, "host resolution")
					return openshell.Result{Stdout: "192.168.7.9\n"}, nil
				case len(args) == 6 && args[0] == "policy" && args[1] == "set" && args[2] == "--policy" && args[3] != "" && args[4] == "--wait" && args[5] == "sbx_fixed":
					syncStages = append(syncStages, "policy apply")
					return openshell.Result{}, nil
				case reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", "sbx_fixed", "--no-tty", "--timeout", "20", "--", "mkdir", "-p", "/sandbox/.noca/mcp"}):
					syncStages = append(syncStages, "registry mkdir")
					return openshell.Result{}, nil
				case len(args) == 5 && args[0] == "sandbox" && args[1] == "upload" && args[2] == "sbx_fixed" && args[3] != "" && args[4] == sandboxLocalMCPRegistryPath:
					syncStages = append(syncStages, "registry upload")
					return openshell.Result{}, nil
				default:
					t.Fatalf("unexpected runtime call: %#v", args)
					return openshell.Result{}, nil
				}
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	var stdout bytes.Buffer
	manager := NewManager(store, runtime, packages, &stdout)
	manager.IDGenerator = func() string { return "sbx_fixed" }
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	if _, err := manager.CreateManaged(context.Background(), CreateOptions{}); err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}

	wantStages := []string{"policy read", "policy apply", "registry mkdir", "registry upload"}
	if !reflect.DeepEqual(syncStages, wantStages) {
		t.Fatalf("local MCP sync stages = %#v, want %#v", syncStages, wantStages)
	}
	if len(runtime.policySetContents) != 1 {
		t.Fatalf("captured policy set files = %d, want 1", len(runtime.policySetContents))
	}
	policy := runtime.policySetContents[0]
	for _, want := range []string{
		"/usr/local/bin/python3",
		"/usr/local/bin/python3.12",
	} {
		if !strings.Contains(policy, want) {
			t.Fatalf("patched policy missing %q:\n%s", want, policy)
		}
	}
	for _, want := range []string{
		"  synchronizing local MCP policy and discovery\n",
		"  local MCP policy and discovery synchronized\n",
	} {
		if !strings.Contains(stdout.String(), "\n"+want) {
			t.Fatalf("creation output missing %q:\n%s", want, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "[warning]") {
		t.Fatalf("creation output contains warning:\n%s", stdout.String())
	}
}

func TestManagerCreateManagedContinuesWithWarningWhenLocalMCPSyncFails(t *testing.T) {
	writeLocalMCPRegistry(t, validLocalMCPRegistryYAML())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	wantErr := errors.New("forced sync failure")
	var syncStages []string
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{SandboxPackage: "noca-ubuntu-24.04"},
			runFunc: func(args ...string) (openshell.Result, error) {
				switch {
				case reflect.DeepEqual(args, []string{"policy", "get", "sbx_sync_failure", "--base"}):
					syncStages = append(syncStages, "policy read")
					return openshell.Result{}, wantErr
				case reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", "sbx_sync_failure", "--no-tty", "--timeout", "20", "--", "mkdir", "-p", "/sandbox/.noca/mcp"}):
					syncStages = append(syncStages, "registry mkdir")
					return openshell.Result{}, nil
				case len(args) == 5 && args[0] == "sandbox" && args[1] == "upload" && args[2] == "sbx_sync_failure" && args[4] == sandboxLocalMCPRegistryPath:
					syncStages = append(syncStages, "registry upload")
					return openshell.Result{}, nil
				default:
					t.Fatalf("unexpected runtime call: %#v", args)
					return openshell.Result{}, nil
				}
			},
		},
	}
	packages := fakePackages{pkg: sandboxpkg.ExtractedPackage{Name: "noca-ubuntu-24.04", Hash: "pkg-hash", Path: "/tmp/noca-ubuntu-24.04"}}
	var stdout bytes.Buffer
	manager := NewManager(store, runtime, packages, &stdout)
	manager.IDGenerator = func() string { return "sbx_sync_failure" }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if view.Record.ID != "sbx_sync_failure" {
		t.Fatalf("created sandbox ID = %q", view.Record.ID)
	}
	if got, want := syncStages, []string{"policy read"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("local MCP sync stages = %#v, want %#v", got, want)
	}
	wantWarning := "  [warning] local MCP synchronization failed: read local MCP policy: forced sync failure\n"
	if !strings.Contains(stdout.String(), wantWarning) {
		t.Fatalf("creation output missing warning %q:\n%s", wantWarning, stdout.String())
	}
	if strings.Contains(stdout.String(), "local MCP policy and discovery synchronized\n") {
		t.Fatalf("creation output contains sync success after failure:\n%s", stdout.String())
	}
}

func TestManagerCreateManagedReconcilesMissingLocalMCPRegistryWithoutWarning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	var syncStages []string
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{SandboxPackage: "noca-ubuntu-24.04"},
			runFunc: func(args ...string) (openshell.Result, error) {
				switch {
				case reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", "sbx_empty", "--no-tty", "--timeout", "20", "--", "mkdir", "-p", "/sandbox/.noca/mcp"}):
					syncStages = append(syncStages, "registry mkdir")
					return openshell.Result{}, nil
				case len(args) == 5 && args[0] == "sandbox" && args[1] == "upload" && args[2] == "sbx_empty" && args[4] == sandboxLocalMCPRegistryPath:
					syncStages = append(syncStages, "registry upload")
					content, err := os.ReadFile(args[3])
					if err != nil || strings.TrimSpace(string(content)) != "servers: {}" {
						t.Fatalf("empty registry upload = %q, error = %v", content, err)
					}
					return openshell.Result{}, nil
				case reflect.DeepEqual(args, []string{"policy", "get", "sbx_empty", "--base"}):
					syncStages = append(syncStages, "policy read")
					return policyCommandOutput("version: 1\nnetwork_policies: {}\n"), nil
				default:
					t.Fatalf("unexpected runtime call: %#v", args)
					return openshell.Result{}, nil
				}
			},
		},
	}
	packages := fakePackages{pkg: sandboxpkg.ExtractedPackage{Name: "noca-ubuntu-24.04", Hash: "pkg-hash", Path: "/tmp/noca-ubuntu-24.04"}}
	var stdout bytes.Buffer
	manager := NewManager(store, runtime, packages, &stdout)
	manager.IDGenerator = func() string { return "sbx_empty" }

	if _, err := manager.CreateManaged(context.Background(), CreateOptions{}); err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	wantStages := []string{"registry mkdir", "registry upload", "policy read"}
	if !reflect.DeepEqual(syncStages, wantStages) {
		t.Fatalf("local MCP sync stages = %#v, want %#v", syncStages, wantStages)
	}
	if !strings.Contains(stdout.String(), "\n  local MCP policy and discovery synchronized\n") {
		t.Fatalf("creation output missing sync success:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "[warning]") {
		t.Fatalf("creation output contains warning for missing registry:\n%s", stdout.String())
	}
}

func TestManagerCreateManagedWithParserRewriteFailureSavesParserDisabled(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			SandboxPackage:   "noca-ubuntu-24.04",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
		runFunc: func(args ...string) (openshell.Result, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "[parser]") {
				return openshell.Result{Stdout: "enabled = false\n"}, errors.New("rewrite failed")
			}
			if strings.Contains(joined, "sandbox create") {
				return fakeCreatedSandboxResult("sbx_parser"), nil
			}
			return openshell.Result{}, nil
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}

	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_parser" }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{Parser: true})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if view.Record.ParserEnabled {
		t.Fatalf("view ParserEnabled = true, want false after rewrite failure")
	}
	record, getErr := store.GetSandbox("sbx_parser")
	if getErr != nil {
		t.Fatalf("GetSandbox() error = %v", getErr)
	}
	if record.ParserEnabled {
		t.Fatalf("stored ParserEnabled = true, want false after rewrite failure")
	}
	foundParserRewrite := false
	for _, args := range runtime.runArgs {
		if strings.Contains(strings.Join(args, " "), "[parser]") {
			foundParserRewrite = true
			break
		}
	}
	if !foundParserRewrite {
		t.Fatalf("runtime calls missing parser rewrite: %#v", runtime.runArgs)
	}
}

func TestManagerRequiresCodexForKnownImage(t *testing.T) {
	for _, opts := range []CreateOptions{
		{AgentImage: sandboxpkg.CodexSandboxBaseImage},
		{AgentImage: sandboxpkg.CodexSandboxImageRepo, BaseTag: sandboxpkg.CodexSandboxImageTag},
	} {
		manager := NewManager(NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml")), nil, fakePackages{}, io.Discard)
		_, err := manager.CreateManaged(t.Context(), opts)
		if err == nil || !strings.Contains(err.Error(), "requires --codex") {
			t.Fatalf("opts=%+v: expected rejection before runtime initialization, got %v", opts, err)
		}
	}
	const want = "noca-codex:local"
	if got := selectedBaseImageForCreateOptions(CreateOptions{Codex: true}); got != want {
		t.Fatalf("default Codex image = %q, want %q", got, want)
	}
}

func TestManagerCreateManagedRecordsLiteMetadata(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{
		fakeRuntime: fakeRuntime{
			compat: openshell.Compatibility{
				NOCAVersion:      "dev",
				OpenShellVersion: "v0.0.25",
				SandboxPackage:   "noca-ubuntu-24.04",
				Assets: map[string]openshell.Asset{
					"darwin-arm64": {Platform: "darwin-arm64"},
				},
			},
		},
	}
	packages := fakePackages{
		pkg: sandboxpkg.ExtractedPackage{
			Name: "noca-ubuntu-24.04",
			Hash: "pkg-hash",
			Path: "/tmp/noca-ubuntu-24.04",
		},
	}
	manager := NewManager(store, runtime, packages, io.Discard)
	manager.IDGenerator = func() string { return "sbx_lite" }
	manager.Now = func() time.Time { return time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC) }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{Lite: true})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if !view.Record.Lite || view.Record.AgentRuntime != sandboxpkg.RuntimeNative {
		t.Fatalf("view lite metadata = lite:%t runtime:%q", view.Record.Lite, view.Record.AgentRuntime)
	}
	record, err := store.GetSandbox("sbx_lite")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
	if !record.Lite || record.AgentRuntime != sandboxpkg.RuntimeNative {
		t.Fatalf("stored lite metadata = lite:%t runtime:%q", record.Lite, record.AgentRuntime)
	}
}

func TestManagerDestroyInvokesOpenShellDelete(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{ID: "sbx_123"}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	if err := manager.Destroy(context.Background(), "sbx_123"); err != nil {
		t.Fatalf("Destroy() error = %v", err)
	}

	wantArgs := []string{"sandbox", "delete", "sbx_123"}
	if !reflect.DeepEqual(runtime.runArgs[0], wantArgs) {
		t.Fatalf("run args = %#v, want %#v", runtime.runArgs[0], wantArgs)
	}
}

func TestManagerDestroyRemovesSandboxFromLinkedVM(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.UpsertSandbox(Record{ID: "sbx_123", LinkedVM: "vm-alpha", LinkedVMHost: "10.0.0.10"}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	if err := manager.Destroy(context.Background(), "sbx_123"); err != nil {
		t.Fatalf("Destroy() error = %v", err)
	}

	if _, err := store.GetSandbox("sbx_123"); err == nil {
		t.Fatal("GetSandbox() error = nil, want sandbox removed")
	}
}

func TestManagerDestroyIgnoresMissingLinkedVMRecord(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.UpsertSandbox(Record{ID: "sbx_123", LinkedVM: "vm-missing", LinkedVMHost: "10.0.0.10"}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	if err := manager.Destroy(context.Background(), "sbx_123"); err != nil {
		t.Fatalf("Destroy() error = %v", err)
	}

	if _, err := store.GetSandbox("sbx_123"); err == nil {
		t.Fatal("GetSandbox() error = nil, want sandbox removed")
	}
}

func TestManagerDestroyRemovesRegistryRecordWhenSandboxIsAlreadyMissing(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{
		ID:                "sbx_missing",
		State:             "missing",
		LinkedVM:          "vm-stale",
		ActiveTaskID:      "task-stale",
		GatewayName:       "local",
		GatewayEndpoint:   "https://127.0.0.1:8080",
		Workspace:         "default",
		OpenShellObjectID: "obj-stale",
	}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}
	runtime := &fakeRuntime{
		runResult: openshell.Result{Stderr: `Error: code: 'Some requested entity was not found', message: "sandbox not found"`},
		runErr:    errors.New("exit status 1"),
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	if err := manager.Destroy(context.Background(), record.ID); err != nil {
		t.Fatalf("Destroy() error = %v", err)
	}
	if _, err := store.GetSandbox(record.ID); err == nil {
		t.Fatal("stale sandbox registry record was not removed")
	}
	wantArgs := []string{"sandbox", "delete", record.ID}
	if !reflect.DeepEqual(runtime.runArgs, [][]string{wantArgs}) {
		t.Fatalf("runtime calls = %#v, want %#v", runtime.runArgs, wantArgs)
	}
}

func TestManagerDestroyDoesNotTreatOtherNotFoundErrorsAsMissingSandbox(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{ID: "sbx_keep", State: "missing", LinkedVM: "vm-keep"}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}
	runtime := &fakeRuntime{
		runResult: openshell.Result{Stderr: "gateway registration not found"},
		runErr:    errors.New("exit status 1"),
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	err := manager.Destroy(context.Background(), record.ID)
	if err == nil {
		t.Fatalf("Destroy() error = %v", err)
	}
	var openShellErr *OpenShellError
	if !errors.As(err, &openShellErr) || !strings.Contains(openShellErr.Output, "gateway registration not found") {
		t.Fatalf("Destroy() error = %#v, want OpenShell gateway error", err)
	}
	got, getErr := store.GetSandbox(record.ID)
	if getErr != nil {
		t.Fatalf("GetSandbox() error = %v", getErr)
	}
	if !reflect.DeepEqual(got, record) {
		t.Fatalf("sandbox record = %#v, want %#v", got, record)
	}
}

func TestManagerDestroyDoesNotMutateRegistriesWhenOpenShellDeleteFails(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{ID: "sbx_123", LinkedVM: "vm-alpha", LinkedVMHost: "10.0.0.10"}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{runErr: errors.New("sandbox delete failed")}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	if err := manager.Destroy(context.Background(), "sbx_123"); err == nil {
		t.Fatal("Destroy() error = nil, want delete failure")
	}

	gotSandbox, err := store.GetSandbox("sbx_123")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
	if !reflect.DeepEqual(gotSandbox, record) {
		t.Fatalf("sandbox = %#v, want %#v", gotSandbox, record)
	}
}

func TestManagerCreateManagedReturnsOpenShellOutputOnFailure(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			SandboxPackage:   "noca-ubuntu-24.04",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
		runResult: openshell.Result{Stdout: "gateway needs start\n", Stderr: "daemon missing\n"},
		runErr:    errors.New("sandbox create failed"),
	}

	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	_, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil {
		t.Fatalf("expected error")
	}

	var openShellErr *OpenShellError
	if !errors.As(err, &openShellErr) {
		t.Fatalf("error = %T, want *OpenShellError", err)
	}
	if openShellErr.Output != "gateway needs start\ndaemon missing" {
		t.Fatalf("output = %q", openShellErr.Output)
	}
}

func TestManagerCreateManagedRetainsRecoveryRecordForUnstructuredCreateOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stdout string
	}{
		{name: "malformed JSON", stdout: `{"id":`},
		{name: "unexpected JSON", stdout: `{"status":"ready"}`},
		{name: "human output", stdout: "Created sandbox: sbx_bad\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testUnstructuredCreateOutput(t, tc.stdout)
		})
	}
}

func testUnstructuredCreateOutput(t *testing.T, stdout string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{createResult: openshell.Result{Stdout: stdout}}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_bad" }
	_, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "did not return a structured JSON identity") {
		t.Fatalf("CreateManaged() error = %v, want structured JSON failure", err)
	}
	record, getErr := store.GetSandbox("sbx_bad")
	if getErr != nil {
		t.Fatalf("creation recovery record was not persisted: %v", getErr)
	}
	if record.State != "creating" || record.OpenShellObjectID != "" || record.Workspace != "default" || record.InstallationID == "" {
		t.Fatalf("creation recovery record = %#v", record)
	}
	if len(runtime.runArgs) != 1 || !strings.Contains(strings.Join(runtime.runArgs[0], " "), "sandbox get sbx_bad --output json") {
		t.Fatalf("runtime calls after rejected create = %#v, want one cleanup readback", runtime.runArgs)
	}
}

func TestManagerCreateManagedRollsBackUnstructuredSuccessfulCreateAfterOwnedReadback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_unstructured", "obj-unstructured", "Ready", installationID)
	runtime := &fakeReadyRuntime{createResult: openshell.Result{Stdout: "created sandbox"}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			return openshell.Result{Stdout: identity}, nil
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_unstructured" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "structured JSON identity") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if _, getErr := store.GetSandbox("sbx_unstructured"); getErr == nil {
		t.Fatal("creation recovery record remains after verified rollback")
	}
	if got := joinedRuntimeCalls(runtime.runArgs); !strings.Contains(got, "sandbox get sbx_unstructured --output json") || !strings.Contains(got, "sandbox delete sbx_unstructured") {
		t.Fatalf("cleanup calls = %s", got)
	}
}

func TestManagerCreateManagedRollsBackNotReadyIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_starting", "obj-starting", "Starting", installationID)
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			return openshell.Result{Stdout: identity}, nil
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_starting" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "invalid Ready identity") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if _, getErr := store.GetSandbox("sbx_starting"); getErr == nil {
		t.Fatal("creation recovery record remains after verified rollback")
	}
	if got := joinedRuntimeCalls(runtime.runArgs); !strings.Contains(got, "sandbox delete sbx_starting") {
		t.Fatalf("cleanup calls = %s", got)
	}
}

func TestManagerCreateManagedRetriesReadbackWithCleanupContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_readback", "obj-readback", "Ready", installationID)
	getCalls := 0
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			getCalls++
			if getCalls == 1 {
				return openshell.Result{}, errors.New("temporary readback failure")
			}
			return openshell.Result{Stdout: identity}, nil
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_readback" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "verify created sandbox") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if getCalls != 2 {
		t.Fatalf("sandbox get calls = %d, want primary readback and cleanup readback", getCalls)
	}
	if _, getErr := store.GetSandbox("sbx_readback"); getErr == nil {
		t.Fatal("creation recovery record remains after verified rollback")
	}
}

func TestManagerCreateManagedRefusesRollbackAfterObjectIdentityChanges(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	created := testOwnedSandboxJSON("sbx_replaced", "obj-created", "Ready", installationID)
	replacement := testOwnedSandboxJSON("sbx_replaced", "obj-replacement", "Ready", installationID)
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: created}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			return openshell.Result{Stdout: replacement}, nil
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_replaced" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "object identity changed") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	record, getErr := store.GetSandbox("sbx_replaced")
	if getErr != nil {
		t.Fatalf("GetSandbox() error = %v", getErr)
	}
	if record.State != "creating" || record.OpenShellObjectID != "obj-created" {
		t.Fatalf("recovery record = %#v", record)
	}
	if strings.Contains(joinedRuntimeCalls(runtime.runArgs), "sandbox delete") {
		t.Fatalf("replacement sandbox was deleted: %#v", runtime.runArgs)
	}
}

func TestManagerCreateManagedRetainsVerifiedRecordWhenRollbackDeleteFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_delete_fail", "obj-delete-fail", "Starting", installationID)
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "sandbox get") {
			return openshell.Result{Stdout: identity}, nil
		}
		if strings.Contains(joined, "sandbox delete") {
			return openshell.Result{Stderr: "delete denied"}, errors.New("delete failed")
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_delete_fail" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "invalid Ready identity") || !strings.Contains(err.Error(), "automatic cleanup failed to delete") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	record, getErr := store.GetSandbox("sbx_delete_fail")
	if getErr != nil {
		t.Fatalf("GetSandbox() error = %v", getErr)
	}
	if record.State != "creating" || record.OpenShellObjectID != "obj-delete-fail" {
		t.Fatalf("recovery record = %#v", record)
	}
}

func TestManagerCreateManagedFinalizationPreservesConcurrentMetadata(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_merge", "obj-merge", "Ready", installationID)
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			record, getErr := store.GetSandbox("sbx_merge")
			if getErr != nil {
				return openshell.Result{}, getErr
			}
			record.LinkedVM = "vm-concurrent"
			record.LinkedVMHost = "10.0.0.9"
			record.ActiveTaskID = "task-concurrent"
			if upsertErr := store.UpsertSandbox(record); upsertErr != nil {
				return openshell.Result{}, upsertErr
			}
			return openshell.Result{Stdout: identity}, nil
		}
		return openshell.Result{}, errors.New("skip optional MCP sync")
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_merge" }

	view, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err != nil {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if view.Record.State != "ready" || view.Record.LinkedVM != "vm-concurrent" || view.Record.LinkedVMHost != "10.0.0.9" || view.Record.ActiveTaskID != "task-concurrent" {
		t.Fatalf("final record = %#v", view.Record)
	}
}

func TestManagerCreateManagedRetainsChangedGenerationAfterFinalizationFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_final_fail", "obj-final-fail", "Ready", installationID)
	runtime := finalizationFailureRuntime(store, identity)
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_final_fail" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "save sandbox metadata") || !strings.Contains(err.Error(), "registry record changed during creation") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	record, getErr := store.GetSandbox("sbx_final_fail")
	if getErr != nil {
		t.Fatalf("changed registry generation was removed: %v", getErr)
	}
	if record.LinkedVM != "vm-replacement-generation" {
		t.Fatalf("changed registry generation = %#v", record)
	}
	if strings.Contains(joinedRuntimeCalls(runtime.runArgs), "sandbox delete") {
		t.Fatalf("sandbox was deleted after registry generation changed: %#v", runtime.runArgs)
	}
}

func finalizationFailureRuntime(store *Store, identity string) *fakeReadyRuntime {
	changedGeneration := false
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			return openshell.Result{Stdout: identity}, nil
		}
		if !changedGeneration {
			changedGeneration = true
			record, err := store.GetSandbox("sbx_final_fail")
			if err != nil {
				return openshell.Result{}, err
			}
			record.CreatedAt = record.CreatedAt.Add(time.Second)
			record.LinkedVM = "vm-replacement-generation"
			if err := store.UpsertSandbox(record); err != nil {
				return openshell.Result{}, err
			}
		}
		return openshell.Result{}, errors.New("skip optional MCP sync")
	}
	return runtime
}

func TestManagerCreateManagedPreflightsGatewayIdentityBeforeCreating(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &incompleteGatewayReadyRuntime{}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_gateway_missing" }

	_, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "gateway identity is incomplete") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if runtime.createID != "" {
		t.Fatalf("OpenShell create was called for %q", runtime.createID)
	}
	if records, listErr := store.ListSandboxes(); listErr != nil || len(records) != 0 {
		t.Fatalf("registry = %#v, error = %v", records, listErr)
	}
}

func TestManagerCreateManagedRequiresImmutableOwnershipCreateSupport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &unownedCreateRuntime{}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_unowned" }

	_, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "immutable ownership labels") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if runtime.runCalls != 0 {
		t.Fatalf("runtime Run calls = %d, want none", runtime.runCalls)
	}
	if records, listErr := store.ListSandboxes(); listErr != nil || len(records) != 0 {
		t.Fatalf("registry = %#v, error = %v", records, listErr)
	}
}

func TestManagerCreateManagedCleanupIgnoresCancelledCallerContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_cancelled", "obj-cancelled", "Ready", installationID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	getCalls := 0
	deleteUsedLiveContext := false
	runtime := cancelledCleanupRuntime(t, identity, ctx, cancel, &getCalls, &deleteUsedLiveContext)
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_cancelled" }

	_, err = manager.CreateManaged(ctx, CreateOptions{})
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateManaged() error = %v, want context cancellation", err)
	}
	if getCalls != 2 || !deleteUsedLiveContext {
		t.Fatalf("cleanup get calls = %d, delete used live context = %t", getCalls, deleteUsedLiveContext)
	}
	if _, getErr := store.GetSandbox("sbx_cancelled"); getErr == nil {
		t.Fatal("creation recovery record remains after cancellation rollback")
	}
}

func cancelledCleanupRuntime(t *testing.T, identity string, callerCtx context.Context, cancel context.CancelFunc, getCalls *int, deleteUsedLiveContext *bool) *fakeReadyRuntime {
	t.Helper()
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runContextFunc = func(callCtx context.Context, args ...string) (openshell.Result, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "sandbox get") {
			*getCalls++
			if *getCalls == 1 {
				cancel()
				return openshell.Result{}, callerCtx.Err()
			}
			if callCtx.Err() != nil {
				t.Fatalf("cleanup readback inherited cancelled context: %v", callCtx.Err())
			}
			return openshell.Result{Stdout: identity}, nil
		}
		if strings.Contains(joined, "sandbox delete") {
			*deleteUsedLiveContext = callCtx.Err() == nil
		}
		return openshell.Result{}, nil
	}
	return runtime
}

func TestManagerCreateManagedDoesNotDeleteForeignSameNameAfterCreateError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	foreign := testOwnedSandboxJSON("sbx_collision", "obj-foreign", "Ready", "another-installation")
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createErr: errors.New("name already exists")}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			return openshell.Result{Stdout: foreign}, nil
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_collision" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "name already exists") || !strings.Contains(err.Error(), "ownership labels did not match") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if strings.Contains(joinedRuntimeCalls(runtime.runArgs), "sandbox delete") {
		t.Fatalf("foreign sandbox was deleted: %#v", runtime.runArgs)
	}
	if _, getErr := store.GetSandbox("sbx_collision"); getErr == nil {
		t.Fatal("provisional record remains for a proven foreign collision")
	}
	if installationID == "another-installation" {
		t.Fatal("test installation identity unexpectedly matched foreign identity")
	}
}

func TestManagerCreateManagedTreatsMissingSandboxAsCompletedRollback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	installationID, err := InstallationID()
	if err != nil {
		t.Fatal(err)
	}
	identity := testOwnedSandboxJSON("sbx_gone", "obj-missing", "Starting", installationID)
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{forceRunFunc: true}, createResult: openshell.Result{Stdout: identity}}
	runtime.runFunc = func(args ...string) (openshell.Result, error) {
		if strings.Contains(strings.Join(args, " "), "sandbox get") {
			return openshell.Result{Stderr: "sandbox not found"}, errors.New("not found")
		}
		return openshell.Result{}, nil
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_gone" }

	_, err = manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "invalid Ready identity") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if strings.Contains(joinedRuntimeCalls(runtime.runArgs), "sandbox delete") {
		t.Fatalf("delete was issued for an already missing sandbox: %#v", runtime.runArgs)
	}
	if _, getErr := store.GetSandbox("sbx_gone"); getErr == nil {
		t.Fatal("creation recovery record remains for missing sandbox")
	}
}

func TestManagerCreateManagedRefusesToReplaceIDInsertedAfterAllocation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	existing := Record{ID: "sbx_raced", State: "ready", LinkedVM: "vm-existing"}
	runtime := &fakeReadyRuntime{}
	manager := NewManager(store, runtime, insertingPackages{store: store, record: existing}, io.Discard)
	manager.IDGenerator = func() string { return "sbx_raced" }

	_, err := manager.CreateManaged(context.Background(), CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "already exists in the local registry") {
		t.Fatalf("CreateManaged() error = %v", err)
	}
	if runtime.createID != "" {
		t.Fatalf("OpenShell create was called for %q", runtime.createID)
	}
	got, getErr := store.GetSandbox("sbx_raced")
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !reflect.DeepEqual(got, existing) {
		t.Fatalf("existing record = %#v, want %#v", got, existing)
	}
}

func TestManagerStatusMarksMissingSandboxAsDrifted(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{ID: "sbx_missing", State: "created"}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{
		runErr: errors.New("sandbox not found"),
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.Status(context.Background(), "sbx_missing")
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}

	if !view.Drifted {
		t.Fatalf("expected drifted view")
	}
	if view.Record.State != "missing" {
		t.Fatalf("state = %q, want missing", view.Record.State)
	}
}

func TestManagerListUsesOpenShellInventoryAndUpdatesRegistry(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	existing := Record{
		ID:                 "sbx_live",
		Mode:               "managed",
		CreatedAt:          time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		UpdatedAt:          time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		NOCAVersion:        "dev",
		OpenShellVersion:   "v0.0.25",
		SandboxPackage:     "noca-ubuntu-24.04",
		SandboxPackageHash: "pkg-hash",
		HostPlatform:       "darwin-arm64",
		State:              "created",
		LastRefreshAt:      time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		ParserEnabled:      true,
	}
	if err := store.UpsertSandbox(existing); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
		runResult: openshell.Result{
			Stdout: `[
  {"id":"obj-live","name":"sbx_live","workspace":"default","phase":"Ready","labels":{}},
  {"id":"obj-foreign","name":"sbx_foreign","workspace":"default","phase":"Running","labels":{}}
]`,
		},
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	views, err := manager.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("len(views) = %d, want 1", len(views))
	}
	if got := runtime.runArgs[0]; !reflect.DeepEqual(got, []string{"sandbox", "list", "--all-workspaces", "--page-size", "100", "--output", "json"}) {
		t.Fatalf("run args = %#v, want structured sandbox list", got)
	}
	if views[0].Record.ID != "sbx_live" || views[0].Record.State != "ready" {
		t.Fatalf("first view = %#v", views[0].Record)
	}
	if views[0].Record.SandboxPackage != "noca-ubuntu-24.04" {
		t.Fatalf("existing metadata was not preserved: %#v", views[0].Record)
	}
	if !views[0].Record.ParserEnabled {
		t.Fatalf("existing parser state was not preserved: %#v", views[0].Record)
	}
	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatalf("ListSandboxes() error = %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("len(records) = %d, want 1; foreign live sandbox must not be imported", len(records))
	}
}

func TestManagerStatusPreservesParserState(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{ID: "sbx_parser", State: "created", ParserEnabled: true}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{
		runResult: openshell.Result{Stdout: `{"id":"obj-parser","name":"sbx_parser","workspace":"default","phase":"Ready","labels":{}}`},
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	view, err := manager.Status(context.Background(), "sbx_parser")
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if !view.Record.ParserEnabled {
		t.Fatalf("ParserEnabled = false, want preserved true")
	}
	if got, want := runtime.runArgs[0], []string{"--workspace", "default", "sandbox", "get", "sbx_parser", "--output", "json"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("run args = %#v, want %#v", got, want)
	}
	stored, err := store.GetSandbox("sbx_parser")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
	if !stored.ParserEnabled {
		t.Fatalf("stored ParserEnabled = false, want preserved true")
	}
}

func TestManagerListRetainsMissingLocalRecords(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{
		ID:            "sbx_missing",
		Mode:          "managed",
		CreatedAt:     time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		UpdatedAt:     time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		LastRefreshAt: time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		State:         "ready",
	}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.25",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
		runResult: openshell.Result{
			Stdout: "[]",
		},
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC) }

	views, err := manager.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(views) != 1 || views[0].Record.State != "missing" || !views[0].Drifted {
		t.Fatalf("views = %#v, want retained missing record", views)
	}

	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatalf("ListSandboxes() error = %v", err)
	}
	if len(records) != 1 || records[0].ID != "sbx_missing" || records[0].State != "missing" {
		t.Fatalf("records = %#v, want retained missing record", records)
	}
}

func TestManagerListMatchesCompleteSandboxIdentity(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	record := Record{
		ID:                "shared-name",
		State:             "ready",
		Workspace:         "default",
		OpenShellObjectID: "obj-original",
		OwnershipLabels: OwnershipLabelSnapshot{
			ManagedBy:      ManagedByValue,
			InstallationID: "installation-one",
		},
	}
	if err := store.UpsertSandbox(record); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeRuntime{runResult: openshell.Result{Stdout: `[
  {"id":"obj-other-workspace","name":"shared-name","workspace":"other","phase":"Running","labels":{}},
  {"id":"obj-replacement","name":"shared-name","workspace":"default","phase":"Running","labels":{"noca.dev/managed-by":"noca-cli","noca.dev/installation-id":"installation-one"}}
]`}}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC) }

	views, err := manager.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("views = %#v, want one tracked record", views)
	}
	if views[0].Record.State != "missing" || !views[0].Drifted {
		t.Fatalf("view = %#v, want replacement object treated as missing identity", views[0])
	}
	if views[0].Record.OpenShellObjectID != "obj-original" || views[0].Record.Workspace != "default" {
		t.Fatalf("registered identity was overwritten: %#v", views[0].Record)
	}
}

func TestManagerListRecoversOnlySandboxOwnedByThisInstallation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installationID, err := InstallationID()
	if err != nil {
		t.Fatalf("InstallationID() error = %v", err)
	}
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{
			NOCAVersion:      "dev",
			OpenShellVersion: "v0.0.106",
			Assets: map[string]openshell.Asset{
				"darwin-arm64": {Platform: "darwin-arm64"},
			},
		},
		runResults: []openshell.Result{
			{Stdout: fmt.Sprintf(`[
  {"id":"obj-owned","name":"owned-one","workspace":"default","phase":"Ready","labels":{"%s":"%s","%s":"%s"}},
  {"id":"obj-other","name":"owned-other","workspace":"other","phase":"Ready","labels":{"%s":"%s","%s":"%s"}},
  {"id":"obj-foreign","name":"foreign-one","workspace":"default","phase":"Ready","labels":{"%s":"%s","%s":"someone-else"}}
]`, ManagedByLabel, ManagedByValue, InstallationLabel, installationID, ManagedByLabel, ManagedByValue, InstallationLabel, installationID, ManagedByLabel, ManagedByValue, InstallationLabel)},
		},
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 8, 26, 16, 30, 0, 0, time.UTC) }

	views, err := manager.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("views = %#v, want one recovered owned sandbox", views)
	}
	record := views[0].Record
	if record.ID != "owned-one" || record.OpenShellObjectID != "obj-owned" || record.Workspace != "default" || record.GatewayName != "local" || record.GatewayEndpoint != "https://127.0.0.1:8080" || record.InstallationID != installationID {
		t.Fatalf("recovered record = %#v", record)
	}
	if !views[0].Drifted {
		t.Fatal("recovered view Drifted = false, want true")
	}
	if got := len(runtime.runArgs); got != 1 {
		t.Fatalf("runtime calls = %d, want inventory only", got)
	}
}

func TestManagerListMergesConcurrentRegistryMutations(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installationID, err := InstallationID()
	if err != nil {
		t.Fatalf("InstallationID() error = %v", err)
	}
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.SaveRegistry([]Record{
		{ID: "sbx-live", State: "created", LinkedVM: "vm-old", LinkedVMHost: "10.0.0.1"},
		{ID: "sbx-delete", State: "ready"},
	}); err != nil {
		t.Fatalf("SaveRegistry() error = %v", err)
	}

	inventoryStarted := make(chan struct{})
	releaseInventory := make(chan struct{})
	runtime := &fakeRuntime{
		compat: openshell.Compatibility{OpenShellVersion: "v0.0.106", Assets: map[string]openshell.Asset{"darwin-arm64": {Platform: "darwin-arm64"}}},
		runFunc: func(...string) (openshell.Result, error) {
			close(inventoryStarted)
			<-releaseInventory
			return openshell.Result{Stdout: fmt.Sprintf(`[
  {"id":"obj-live","name":"sbx-live","workspace":"default","phase":"Running","labels":{}},
  {"id":"obj-delete","name":"sbx-delete","workspace":"default","phase":"Ready","labels":{}},
  {"id":"obj-recovered","name":"sbx-recovered","workspace":"default","phase":"Ready","labels":{"%s":"%s","%s":"%s"}},
  {"id":"obj-foreign","name":"sbx-foreign","workspace":"default","phase":"Ready","labels":{}},
  {"id":"obj-other","name":"sbx-other","workspace":"other","phase":"Ready","labels":{"%s":"%s","%s":"%s"}}
]`, ManagedByLabel, ManagedByValue, InstallationLabel, installationID, ManagedByLabel, ManagedByValue, InstallationLabel, installationID)}, nil
		},
	}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC) }

	type listResult struct {
		views []View
		err   error
	}
	done := make(chan listResult, 1)
	go func() {
		views, err := manager.List(context.Background())
		done <- listResult{views: views, err: err}
	}()
	<-inventoryStarted
	mutateSandboxStoreDuringList(t, store)
	close(releaseInventory)

	result := <-done
	assertConcurrentListViews(t, result.views, result.err)
	assertConcurrentListRecords(t, store)
}

func mutateSandboxStoreDuringList(t *testing.T, store *Store) {
	t.Helper()
	live, err := store.GetSandbox("sbx-live")
	if err != nil {
		t.Fatalf("GetSandbox(sbx-live) error = %v", err)
	}
	live.LinkedVM, live.LinkedVMHost, live.ParserEnabled = "vm-new", "10.0.0.9", true
	if err := store.UpsertSandbox(live); err != nil {
		t.Fatalf("concurrent UpsertSandbox(sbx-live) error = %v", err)
	}
	if err := store.UpsertSandbox(Record{ID: "sbx-added", State: "created", LinkedVM: "vm-added"}); err != nil {
		t.Fatalf("concurrent UpsertSandbox(sbx-added) error = %v", err)
	}
	if err := store.DeleteSandbox("sbx-delete"); err != nil {
		t.Fatalf("concurrent DeleteSandbox() error = %v", err)
	}
}

func assertConcurrentListViews(t *testing.T, views []View, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("views = %#v, want current live and recovered records", views)
	}
	viewByID := make(map[string]View, len(views))
	for _, view := range views {
		viewByID[view.Record.ID] = view
	}
	if got := viewByID["sbx-live"].Record; got.State != "running" || got.LinkedVM != "vm-new" || got.LinkedVMHost != "10.0.0.9" || !got.ParserEnabled {
		t.Fatalf("merged live view = %#v", got)
	}
	if got := viewByID["sbx-recovered"].Record; got.ID == "" || !viewByID["sbx-recovered"].Drifted {
		t.Fatalf("recovered view = %#v", viewByID["sbx-recovered"])
	}
	if _, exists := viewByID["sbx-delete"]; exists {
		t.Fatal("concurrently deleted record was returned from stale inventory")
	}
}

func assertConcurrentListRecords(t *testing.T, store *Store) {
	t.Helper()
	records, err := store.ListSandboxes()
	if err != nil {
		t.Fatalf("ListSandboxes() error = %v", err)
	}
	recordByID := make(map[string]Record, len(records))
	for _, record := range records {
		recordByID[record.ID] = record
	}
	if _, exists := recordByID["sbx-delete"]; exists {
		t.Fatal("concurrently deleted record was resurrected")
	}
	if got := recordByID["sbx-added"]; got.LinkedVM != "vm-added" || got.State != "created" {
		t.Fatalf("concurrently added record = %#v, want unchanged", got)
	}
	if got := recordByID["sbx-live"]; got.LinkedVM != "vm-new" || got.State != "running" || !got.ParserEnabled {
		t.Fatalf("stored merged record = %#v", got)
	}
	if _, exists := recordByID["sbx-recovered"]; !exists {
		t.Fatal("owned untracked live sandbox was not recovered")
	}
	if _, exists := recordByID["sbx-foreign"]; exists {
		t.Fatal("foreign sandbox was recovered")
	}
	if _, exists := recordByID["sbx-other"]; exists {
		t.Fatal("wrong-workspace sandbox was recovered")
	}
}

func TestManagerStatusMergesConcurrentMetadataUpdate(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.UpsertSandbox(Record{ID: "sbx-status", State: "created", LinkedVM: "vm-old"}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}
	statusStarted := make(chan struct{})
	releaseStatus := make(chan struct{})
	runtime := &fakeRuntime{runFunc: func(...string) (openshell.Result, error) {
		close(statusStarted)
		<-releaseStatus
		return openshell.Result{Stdout: `{"id":"obj-status","name":"sbx-status","workspace":"default","phase":"Ready","labels":{}}`}, nil
	}}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)
	manager.Now = func() time.Time { return time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC) }

	type statusResult struct {
		view View
		err  error
	}
	done := make(chan statusResult, 1)
	go func() {
		view, err := manager.Status(context.Background(), "sbx-status")
		done <- statusResult{view: view, err: err}
	}()
	<-statusStarted
	current, err := store.GetSandbox("sbx-status")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
	current.LinkedVM = "vm-new"
	current.LinkedVMHost = "10.0.0.9"
	current.ParserEnabled = true
	if err := store.UpsertSandbox(current); err != nil {
		t.Fatalf("concurrent UpsertSandbox() error = %v", err)
	}
	close(releaseStatus)

	result := <-done
	if result.err != nil {
		t.Fatalf("Status() error = %v", result.err)
	}
	if got := result.view.Record; got.State != "ready" || got.LinkedVM != "vm-new" || got.LinkedVMHost != "10.0.0.9" || !got.ParserEnabled {
		t.Fatalf("status view = %#v, want refreshed state and current metadata", got)
	}
	stored, err := store.GetSandbox("sbx-status")
	if err != nil {
		t.Fatalf("GetSandbox() error = %v", err)
	}
	if stored.LinkedVM != "vm-new" || !stored.ParserEnabled || stored.State != "ready" {
		t.Fatalf("stored record = %#v", stored)
	}
}

func TestManagerStatusDoesNotResurrectConcurrentDeletion(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	if err := store.UpsertSandbox(Record{ID: "sbx-status", State: "created"}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}
	statusStarted := make(chan struct{})
	releaseStatus := make(chan struct{})
	runtime := &fakeRuntime{runFunc: func(...string) (openshell.Result, error) {
		close(statusStarted)
		<-releaseStatus
		return openshell.Result{Stdout: `{"id":"obj-status","name":"sbx-status","workspace":"default","phase":"Ready","labels":{}}`}, nil
	}}
	manager := NewManager(store, runtime, fakePackages{}, io.Discard)

	done := make(chan error, 1)
	go func() {
		_, err := manager.Status(context.Background(), "sbx-status")
		done <- err
	}()
	<-statusStarted
	if err := store.DeleteSandbox("sbx-status"); err != nil {
		t.Fatalf("DeleteSandbox() error = %v", err)
	}
	close(releaseStatus)

	err := <-done
	if err == nil || !strings.Contains(err.Error(), `sandbox "sbx-status" was not found in the local registry`) {
		t.Fatalf("Status() error = %v, want registry not-found", err)
	}
	if _, err := store.GetSandbox("sbx-status"); err == nil {
		t.Fatal("Status() resurrected concurrently deleted record")
	}
}

func TestParseLiveSandboxes(t *testing.T) {
	input := `[
  {"id":"obj-1","name":"swift-gecko-2934","workspace":"default","phase":"Ready","labels":{"owner":"one"}},
  {"id":"obj-2","name":"flux-quantum","workspace":"other","phase":"Running","labels":{}}
]`
	got, err := parseLiveSandboxes(input)
	if err != nil {
		t.Fatalf("parseLiveSandboxes() error = %v", err)
	}
	want := []liveSandbox{
		{ID: "swift-gecko-2934", ObjectID: "obj-1", Workspace: "default", State: "ready", Labels: map[string]string{"owner": "one"}},
		{ID: "flux-quantum", ObjectID: "obj-2", Workspace: "other", State: "running", Labels: map[string]string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestParseLiveSandboxesAllowsSameNameInDifferentWorkspaces(t *testing.T) {
	input := `[
  {"id":"obj-default","name":"shared-name","workspace":"default","phase":"Ready","labels":{}},
  {"id":"obj-other","name":"shared-name","workspace":"other","phase":"Running","labels":{}}
]`
	got, err := parseLiveSandboxes(input)
	if err != nil {
		t.Fatalf("parseLiveSandboxes() error = %v", err)
	}
	if len(got) != 2 || got[0].Workspace != "default" || got[1].Workspace != "other" {
		t.Fatalf("got %#v, want both workspace-scoped identities", got)
	}
}

func TestParseLiveSandboxesRejectsDuplicateCompositeIdentity(t *testing.T) {
	input := `[
  {"id":"obj-one","name":"shared-name","workspace":"default","phase":"Ready","labels":{}},
  {"id":"obj-two","name":"shared-name","workspace":"default","phase":"Running","labels":{}}
]`
	if _, err := parseLiveSandboxes(input); err == nil || !strings.Contains(err.Error(), `duplicate sandbox "shared-name" in workspace "default"`) {
		t.Fatalf("parseLiveSandboxes() error = %v, want duplicate composite identity", err)
	}
}

func TestParseLiveSandboxesAcceptsEmptyJSONArray(t *testing.T) {
	input := "[]"
	got, err := parseLiveSandboxes(input)
	if err != nil {
		t.Fatalf("parseLiveSandboxes() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %#v, want no sandboxes", got)
	}
}

func TestParseLiveSandboxesRejectsHumanTable(t *testing.T) {
	input := "NAME CREATED PHASE\ndemo 2026-08-26 16:21:09 Ready\n"
	if _, err := parseLiveSandboxes(input); err == nil {
		t.Fatal("parseLiveSandboxes() error = nil, want strict JSON failure")
	}
}

func TestDeriveState(t *testing.T) {
	cases := map[string]string{
		"State: running":        "running",
		"ready for connections": "ready",
		"created sandbox":       "created",
		"stopped":               "stopped",
		"opaque output":         "unknown",
	}

	for input, want := range cases {
		if got := deriveState(input); got != want {
			t.Fatalf("deriveState(%q) = %q, want %q", input, got, want)
		}
	}
}

func testOwnedSandboxJSON(name, objectID, phase, installationID string) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"workspace":"default","phase":%q,"labels":{%q:%q,%q:%q}}`, objectID, name, phase, ManagedByLabel, ManagedByValue, InstallationLabel, installationID)
}

func joinedRuntimeCalls(calls [][]string) string {
	parts := make([]string, 0, len(calls))
	for _, call := range calls {
		parts = append(parts, strings.Join(call, " "))
	}
	return strings.Join(parts, "\n")
}

type fakeRuntime struct {
	compat            openshell.Compatibility
	runArgs           [][]string
	runResult         openshell.Result
	runErr            error
	runFunc           func(...string) (openshell.Result, error)
	runResults        []openshell.Result
	runErrors         []error
	policySetContents []string
	createdResult     openshell.Result
	forceRunFunc      bool
	runContextFunc    func(context.Context, ...string) (openshell.Result, error)
}

func (f *fakeRuntime) CurrentCompatibility() openshell.Compatibility {
	return f.compat
}

func (f *fakeRuntime) EnsureBinary(context.Context) (string, error) {
	return "/tmp/openshell", nil
}

func (f *fakeRuntime) ManagedGatewayIdentity() (string, string) {
	return "local", "https://127.0.0.1:8080"
}

func (f *fakeRuntime) CreateSandboxOwnedWithEnv(ctx context.Context, id, packagePath string, _ map[string]string, _ map[string]string) (openshell.Result, error) {
	return f.Run(ctx,
		"sandbox", "create",
		"--name", id,
		"--from", filepath.Join(packagePath, "Dockerfile"),
		"--policy", filepath.Join(packagePath, "policy.yaml"),
	)
}

func (f *fakeRuntime) Run(ctx context.Context, args ...string) (out openshell.Result, runErr error) {
	defer func() {
		if strings.Contains(strings.Join(args, " "), "sandbox list") && strings.HasPrefix(strings.TrimSpace(out.Stdout), "[") {
			out.Stdout = `{"sandboxes":` + out.Stdout + `,"next_page_token":""}`
		}
	}()

	f.runArgs = append(f.runArgs, append([]string(nil), args...))
	if f.runContextFunc != nil {
		return f.runContextFunc(ctx, args...)
	}
	f.capturePolicySetContents(args)
	if result, ok := f.createdSandboxGetResult(args); ok {
		return result, nil
	}
	result, err := f.executeRun(args)
	return f.finalizeSandboxCreate(args, result, err)
}

func (f *fakeRuntime) capturePolicySetContents(args []string) {
	if len(args) >= 5 && args[0] == "policy" && args[1] == "set" {
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--policy" {
				content, _ := os.ReadFile(args[i+1])
				f.policySetContents = append(f.policySetContents, string(content))
				break
			}
		}
	}
}

func (f *fakeRuntime) createdSandboxGetResult(args []string) (openshell.Result, bool) {
	if !f.forceRunFunc && len(args) >= 4 && args[0] == "--workspace" && args[2] == "sandbox" && args[3] == "get" && f.createdResult.Stdout != "" {
		return f.createdResult, true
	}
	return openshell.Result{}, false
}

func (f *fakeRuntime) executeRun(args []string) (openshell.Result, error) {
	if f.runFunc != nil {
		return f.runFunc(args...)
	}
	if len(f.runResults) == 0 && len(f.runErrors) == 0 && len(args) == 4 && args[0] == "policy" && args[1] == "get" && args[3] == "--base" {
		return f.defaultPolicyResult(), nil
	}
	callIndex := len(f.runArgs) - 1
	if callIndex < len(f.runResults) || callIndex < len(f.runErrors) {
		return f.indexedRunResult(callIndex)
	}
	if strings.Contains(strings.Join(args, " "), "sandbox get") && f.runResult.Stdout == "" && f.runErr == nil {
		return openshell.Result{Stdout: "State: running\n"}, nil
	}
	return f.runResult, f.runErr
}

func (f *fakeRuntime) defaultPolicyResult() openshell.Result {
	if len(f.policySetContents) > 0 {
		return policyCommandOutput(f.policySetContents[len(f.policySetContents)-1])
	}
	return policyCommandOutput("version: 1\nnetwork_policies: {}\n")
}

func (f *fakeRuntime) indexedRunResult(callIndex int) (openshell.Result, error) {
	var result openshell.Result
	var err error
	if callIndex < len(f.runResults) {
		result = f.runResults[callIndex]
	}
	if callIndex < len(f.runErrors) {
		err = f.runErrors[callIndex]
	}
	return result, err
}

func (f *fakeRuntime) finalizeSandboxCreate(args []string, result openshell.Result, err error) (openshell.Result, error) {
	if len(args) >= 2 && args[0] == "sandbox" && args[1] == "create" && err == nil {
		if strings.TrimSpace(result.Stdout) == "" {
			result = fakeCreatedSandboxResult(argumentValue(args, "--name"))
		}
		f.createdResult = result
	}
	return result, err
}

func argumentValue(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

type fakeReadyRuntime struct {
	fakeRuntime
	createID     string
	createFrom   string
	createEnv    map[string]string
	createResult openshell.Result
	createErr    error
}

type incompleteGatewayReadyRuntime struct {
	fakeReadyRuntime
}

type unownedCreateRuntime struct {
	runCalls int
}

func (*unownedCreateRuntime) CurrentCompatibility() openshell.Compatibility {
	return openshell.Compatibility{Assets: map[string]openshell.Asset{"darwin-arm64": {Platform: "darwin-arm64"}}}
}

func (*unownedCreateRuntime) EnsureBinary(context.Context) (string, error) {
	return "/tmp/openshell", nil
}

func (*unownedCreateRuntime) ManagedGatewayIdentity() (string, string) {
	return "local", "https://127.0.0.1:8080"
}

func (r *unownedCreateRuntime) Run(context.Context, ...string) (openshell.Result, error) {
	r.runCalls++
	return openshell.Result{}, nil
}

func (*incompleteGatewayReadyRuntime) ManagedGatewayIdentity() (string, string) {
	return "", ""
}

func (f *fakeReadyRuntime) CreateSandboxUntilReady(_ context.Context, id, from string) (openshell.Result, error) {
	f.createID = id
	f.createFrom = from
	return f.readyCreateResult(id)
}

func (f *fakeReadyRuntime) CreateSandboxUntilReadyWithEnv(_ context.Context, id, from string, env map[string]string) (openshell.Result, error) {
	f.createID = id
	f.createFrom = from
	f.createEnv = cloneStringMap(env)
	return f.readyCreateResult(id)
}

func (f *fakeReadyRuntime) CreateSandboxOwnedWithEnv(_ context.Context, id, from string, env, _ map[string]string) (openshell.Result, error) {
	f.createID = id
	f.createFrom = from
	f.createEnv = cloneStringMap(env)
	return f.readyCreateResult(id)
}

func (f *fakeReadyRuntime) readyCreateResult(id string) (openshell.Result, error) {
	result := f.createResult
	if strings.TrimSpace(result.Stdout) == "" && f.createErr == nil {
		result = fakeCreatedSandboxResult(id)
	}
	if _, ok := parseCreatedSandbox(result.Stdout); ok {
		f.createdResult = result
	}
	return result, f.createErr
}

func fakeCreatedSandboxResult(id string) openshell.Result {
	installationID, err := InstallationID()
	if err != nil {
		panic(err)
	}
	return openshell.Result{Stdout: fmt.Sprintf(`{"id":"obj-%s","name":%q,"workspace":"default","phase":"Ready","labels":{%q:%q,%q:%q}}`, id, id, ManagedByLabel, ManagedByValue, InstallationLabel, installationID)}
}

type fakePackages struct {
	pkg     sandboxpkg.ExtractedPackage
	configs *[]sandboxpkg.PackageConfig
}

type insertingPackages struct {
	store  *Store
	record Record
}

func (p insertingPackages) EnsureExtracted(sandboxpkg.PackageConfig) (sandboxpkg.ExtractedPackage, error) {
	if err := p.store.UpsertSandbox(p.record); err != nil {
		return sandboxpkg.ExtractedPackage{}, err
	}
	return sandboxpkg.ExtractedPackage{Name: "noca-ubuntu-24.04", Hash: "hash", Path: "/tmp/pkg"}, nil
}

func (f fakePackages) EnsureExtracted(cfg sandboxpkg.PackageConfig) (sandboxpkg.ExtractedPackage, error) {
	if f.configs != nil {
		*f.configs = append(*f.configs, cfg)
	}
	if f.pkg.Name == "" {
		return sandboxpkg.ExtractedPackage{Name: "noca-ubuntu-24.04", Hash: "hash", Path: "/tmp/pkg"}, nil
	}
	return f.pkg, nil
}

func (f fakePackages) VerifyBaseImage(_ context.Context, image string, _ map[string]string) (string, error) {
	return image, nil
}

func (p insertingPackages) VerifyBaseImage(_ context.Context, image string, _ map[string]string) (string, error) {
	return image, nil
}

type fakeRegistryPreparer struct {
	session          sandboxpkg.RegistrySession
	err              error
	prepareCalls     *int
	preparedImages   *[]string
	preparedPolicies *[]sandboxpkg.PullPolicy
}

func TestCustomAgentImageHonorsPullPolicyInAWSMode(t *testing.T) {
	var images []string
	var policies []sandboxpkg.PullPolicy
	manager := NewManager(nil, nil, nil, io.Discard)
	manager.RegistryPreparer = fakeRegistryPreparer{preparedImages: &images, preparedPolicies: &policies}
	creation := managedSandboxCreation{manager: manager, opts: CreateOptions{
		AWS: true, AgentImage: "registry.example/team/agent", BaseTag: "v1", PullPolicy: sandboxpkg.PullPolicyAlways,
	}}
	if err := creation.prepareRegistryAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(images, []string{"registry.example/team/agent:v1"}) || !reflect.DeepEqual(policies, []sandboxpkg.PullPolicy{sandboxpkg.PullPolicyAlways}) {
		t.Fatalf("custom image preparation: images=%v policies=%v", images, policies)
	}
}

func (f fakeRegistryPreparer) PrepareRegistryForImage(_ context.Context, image string, policy sandboxpkg.PullPolicy) (sandboxpkg.RegistrySession, error) {
	if f.prepareCalls != nil {
		*f.prepareCalls++
	}
	if f.preparedImages != nil {
		*f.preparedImages = append(*f.preparedImages, image)
	}
	if f.preparedPolicies != nil {
		*f.preparedPolicies = append(*f.preparedPolicies, policy)
	}
	return f.session, f.err
}

func cloneStringMap(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func TestStoreDoesNotMigrateObsoleteLiteSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sandboxes.yaml")
	if err := os.WriteFile(path, []byte("sandboxes:\n    - id: old-lite\n      lightweight: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(path)
	record, err := store.GetSandbox("old-lite")
	if err != nil || record.Lite {
		t.Fatalf("record = %+v, err = %v", record, err)
	}
	if err := sandboxpkg.ValidateRuntime(record.AgentRuntime); err == nil {
		t.Fatal("obsolete registry record accepted for runtime operations")
	}
}

func TestManagerCreateManagedUsesExplicitCodexImage(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{compat: openshell.Compatibility{SandboxPackage: "noca-ubuntu-24.04"}}}
	var configs []sandboxpkg.PackageConfig
	packages := fakePackages{pkg: sandboxpkg.ExtractedPackage{Name: "noca-ubuntu-24.04", Hash: "hash", Path: "/tmp/package"}, configs: &configs}
	manager := NewManager(store, runtime, packages, io.Discard)
	manager.RegistryPreparer = fakeRegistryPreparer{}
	manager.IDGenerator = func() string { return "codex-image" }
	const image = sandboxpkg.CodexSandboxBaseImage
	view, err := manager.CreateManaged(t.Context(), CreateOptions{Codex: true, AgentImage: image})
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 1 || configs[0].BaseImage != image || configs[0].AgentRuntime != sandboxpkg.RuntimeCodex || view.Record.SandboxBaseImage != image || view.Record.AgentRuntime != sandboxpkg.RuntimeCodex {
		t.Fatalf("Codex image/runtime not retained: configs=%+v record=%+v", configs, view.Record)
	}
}
