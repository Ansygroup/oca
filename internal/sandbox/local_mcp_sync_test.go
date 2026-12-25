// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ansy/oca/internal/config"
	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/openshell"
	"go.yaml.in/yaml/v3"
)

const (
	testAuthorizationSecret      = "Bearer distinctive-sync-secret-7d8f"
	testReplacementAuthorization = "Bearer replacement-secret"
	testLocalMCPResolveScript    = "import socket; infos=socket.getaddrinfo(\"host.openshell.internal\", 8091, type=socket.SOCK_STREAM); print('\\n'.join(sorted({info[4][0] for info in infos})))"
	testLegacyMCPResolveScript   = "import socket; infos=socket.getaddrinfo('host.openshell.internal', 8091, type=socket.SOCK_STREAM); print('\\n'.join(sorted({info[4][0] for info in infos})))"
)

const testMCPPort = 8091

func TestManagerSyncLocalMCPReconcilesChangedPolicyBeforeUploadingRegistry(t *testing.T) {
	registryPath := writeLocalMCPRegistry(t, validLocalMCPRegistryYAML())
	runtime := newLocalMCPSyncRuntime(t, "sbx_sync", registryPath)
	runtime.policyOutput = policyCommandOutput("version: 1\nnetwork_policies: {}\n")
	manager := &Manager{Runtime: runtime}

	if err := manager.SyncLocalMCP(context.Background(), "sbx_sync"); err != nil {
		t.Fatalf("SyncLocalMCP() error = %v", err)
	}

	wantStages := []string{"policy read", "policy apply", "registry mkdir", "registry upload"}
	if got := runtime.callStages(); !reflect.DeepEqual(got, wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, wantStages)
	}
	if len(runtime.policySetContents) != 1 {
		t.Fatalf("policy set contents = %d, want 1", len(runtime.policySetContents))
	}
	endpoints := []localmcp.NetworkEndpoint{{Name: "documents", Host: localMCPHost, Port: testMCPPort}}
	policy := decodeSandboxPolicy(t, []byte(runtime.policySetContents[0]))
	if got, want := policy.NetworkPolicies["allow_local_mcp"], desiredLocalMCPPolicy(endpoints, "192.168.7.9"); !reflect.DeepEqual(got, want) {
		t.Fatalf("allow_local_mcp = %#v, want %#v", got, want)
	}
}

func TestManagerSyncLocalMCPUploadsValidatedPrivateSnapshot(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)
	registryPath := writeLocalMCPRegistry(t, validLocalMCPRegistryYAMLWithAuthorization(testAuthorizationSecret))
	runtime := newLocalMCPSyncRuntime(t, "sbx_snapshot", registryPath)
	runtime.tempRoot = tempRoot
	runtime.policyOutput = policyCommandOutput(exactLocalMCPPolicyYAML())
	runtime.afterStage = func(stage string) {
		if stage != "policy read" {
			return
		}
		replacement := localmcp.Registry{Servers: map[string]localmcp.RegistryServer{
			"documents": {
				URL:           "http://host.openshell.internal:8091/mcp",
				Authorization: testReplacementAuthorization,
			},
		}}
		if err := localmcp.SaveRegistry(registryPath, replacement); err != nil {
			t.Fatalf("replace host registry: %v", err)
		}
	}
	manager := &Manager{Runtime: runtime}

	if err := manager.SyncLocalMCP(context.Background(), "sbx_snapshot"); err != nil {
		t.Fatalf("SyncLocalMCP() error = %v", err)
	}

	if len(runtime.uploadSourcePaths) != 1 {
		t.Fatalf("upload source paths = %d, want 1", len(runtime.uploadSourcePaths))
	}
	if runtime.uploadSourcePaths[0] == registryPath {
		t.Fatalf("upload source = host registry path, want private snapshot")
	}
	if len(runtime.uploadContents) != 1 || strings.Contains(string(runtime.uploadContents[0]), testAuthorizationSecret) {
		t.Fatal("uploaded snapshot contains host authorization")
	}
	if strings.Contains(string(runtime.uploadContents[0]), testReplacementAuthorization) {
		t.Fatal("uploaded snapshot contains replacement authorization")
	}
	var uploaded localmcp.Registry
	if err := yaml.Unmarshal(runtime.uploadContents[0], &uploaded); err != nil {
		t.Fatalf("decode uploaded registry: %v", err)
	}
	if uploaded.Servers["documents"].Authorization != "" || uploaded.Servers["documents"].Relay == nil || uploaded.Servers["documents"].Relay.Server != "documents" {
		t.Fatal("uploaded registry must use a credential-free relay route")
	}
	if len(runtime.uploadModes) != 1 || runtime.uploadModes[0] != 0o600 {
		t.Fatalf("uploaded snapshot mode = %#o, want 0600", runtime.uploadModes)
	}
	assertPathsRemoved(t, runtime.uploadSourcePaths)
}

func TestManagerSyncLocalMCPUploadsEmptyRegistryBeforeStalePolicyRemoval(t *testing.T) {
	tests := []struct {
		name          string
		writeRegistry bool
	}{
		{name: "empty registry", writeRegistry: true},
		{name: "missing registry"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			testEmptyLocalMCPDesiredState(t, test.writeRegistry)
		})
	}
}

func testEmptyLocalMCPDesiredState(t *testing.T, writeRegistry bool) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	registryPath := config.MCPServersRegistryPath()
	if writeRegistry {
		writeRegistryFile(t, registryPath, "servers: {}\n")
	}
	runtime := newLocalMCPSyncRuntime(t, "sbx_empty", registryPath)
	runtime.policyOutput = policyCommandOutput(staleLocalMCPPolicyYAML())
	if err := (&Manager{Runtime: runtime}).SyncLocalMCP(context.Background(), "sbx_empty"); err != nil {
		t.Fatalf("SyncLocalMCP() error = %v", err)
	}
	wantStages := []string{"registry mkdir", "registry upload", "policy read", "policy apply"}
	if got := runtime.callStages(); !reflect.DeepEqual(got, wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, wantStages)
	}
	if len(runtime.policySetContents) != 1 {
		t.Fatalf("policy set contents = %d, want 1", len(runtime.policySetContents))
	}
	if strings.Contains(runtime.policySetContents[0], "allow_local_mcp") {
		t.Fatalf("applied policy still contains allow_local_mcp:\n%s", runtime.policySetContents[0])
	}
	if len(runtime.uploadContents) != 1 {
		t.Fatalf("registry uploads = %d, want 1", len(runtime.uploadContents))
	}
	var uploaded localmcp.Registry
	if err := yaml.Unmarshal(runtime.uploadContents[0], &uploaded); err != nil {
		t.Fatalf("decode empty registry: %v", err)
	}
	if uploaded.Servers == nil || len(uploaded.Servers) != 0 {
		t.Fatalf("uploaded registry = %#v, want an empty servers mapping", uploaded)
	}
	assertPathsRemoved(t, runtime.uploadSourcePaths)
}

func TestManagerSyncLocalMCPRejectsInvalidRegistryBeforeRuntimeCalls(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(*testing.T, string)
		wantErr string
	}{
		{
			name: "load",
			setup: func(t *testing.T, registryPath string) {
				t.Helper()
				if err := os.MkdirAll(registryPath, 0o700); err != nil {
					t.Fatalf("MkdirAll() error = %v", err)
				}
			},
			wantErr: "load local MCP registry",
		},
		{
			name: "validation",
			setup: func(t *testing.T, registryPath string) {
				t.Helper()
				writeRegistryFile(t, registryPath, "servers:\n  invalid:\n    url: ftp://host.openshell.internal:8091/mcp\n    authorization: "+strconv.Quote(testAuthorizationSecret)+"\n")
			},
			wantErr: "validate local MCP registry",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			registryPath := config.MCPServersRegistryPath()
			test.setup(t, registryPath)
			runtime := newLocalMCPSyncRuntime(t, "sbx_invalid", registryPath)
			manager := &Manager{Runtime: runtime}

			err := manager.SyncLocalMCP(context.Background(), "sbx_invalid")
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("SyncLocalMCP() error = %v, want stage %q", err, test.wantErr)
			}
			if strings.Contains(err.Error(), testAuthorizationSecret) {
				t.Fatal("SyncLocalMCP() error contains authorization secret")
			}
			if len(runtime.calls) != 0 {
				t.Fatalf("runtime calls = %#v, want none", runtime.calls)
			}
		})
	}
}

func TestManagerSyncLocalMCPExactPolicySkipsApplyAndStillUploadsRegistry(t *testing.T) {
	registryPath := writeLocalMCPRegistry(t, validLocalMCPRegistryYAML())
	runtime := newLocalMCPSyncRuntime(t, "sbx_exact", registryPath)
	runtime.policyOutput = policyCommandOutput(exactLocalMCPPolicyYAML())
	manager := &Manager{Runtime: runtime}

	if err := manager.SyncLocalMCP(context.Background(), "sbx_exact"); err != nil {
		t.Fatalf("SyncLocalMCP() error = %v", err)
	}

	wantStages := []string{"policy read", "registry mkdir", "registry upload"}
	if got := runtime.callStages(); !reflect.DeepEqual(got, wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, wantStages)
	}
	if len(runtime.policySetContents) != 0 {
		t.Fatalf("policy set contents = %d, want none", len(runtime.policySetContents))
	}
}

func TestManagerSyncLocalMCPNoEndpointsSkipsHostResolution(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)
	t.Setenv("HOME", t.TempDir())
	registryPath := config.MCPServersRegistryPath()
	runtime := newLocalMCPSyncRuntime(t, "sbx_no_endpoints", registryPath)
	runtime.tempRoot = tempRoot
	runtime.policyOutput = policyCommandOutput("version: 1\nnetwork_policies: {}\n")
	manager := &Manager{Runtime: runtime}

	if err := manager.SyncLocalMCP(context.Background(), "sbx_no_endpoints"); err != nil {
		t.Fatalf("SyncLocalMCP() error = %v", err)
	}

	wantStages := []string{"registry mkdir", "registry upload", "policy read"}
	if got := runtime.callStages(); !reflect.DeepEqual(got, wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, wantStages)
	}
	if len(runtime.snapshotPathsSeen) != 1 {
		t.Fatalf("snapshot paths = %#v, want one empty registry", runtime.snapshotPathsSeen)
	}
	assertPathsRemoved(t, runtime.snapshotPathsSeen)
	assertDirectoryEmpty(t, tempRoot)
}

type localMCPSyncErrorCase struct {
	name         string
	hasServers   bool
	policyOutput string
	failStage    string
	wantErr      string
	wantStages   []string
}

func TestManagerSyncLocalMCPWrapsRuntimeErrorsByStage(t *testing.T) {
	tests := []localMCPSyncErrorCase{
		{name: "policy read", hasServers: true, failStage: "policy read", wantErr: "read local MCP policy", wantStages: []string{"policy read"}},
		{name: "policy apply", hasServers: true, policyOutput: "version: 1\nnetwork_policies: {}\n", failStage: "policy apply", wantErr: "apply local MCP policy", wantStages: []string{"policy read", "policy apply", "policy apply"}},
		{name: "registry mkdir", hasServers: true, policyOutput: exactLocalMCPPolicyYAML(), failStage: "registry mkdir", wantErr: "create sandbox local MCP registry directory", wantStages: []string{"policy read", "registry mkdir"}},
		{name: "registry upload", hasServers: true, policyOutput: exactLocalMCPPolicyYAML(), failStage: "registry upload", wantErr: "upload local MCP registry", wantStages: []string{"policy read", "registry mkdir", "registry upload"}},
		{name: "empty registry mkdir", failStage: "registry mkdir", wantErr: "create sandbox local MCP registry directory", wantStages: []string{"registry mkdir"}},
		{name: "empty registry upload", failStage: "registry upload", wantErr: "upload local MCP registry", wantStages: []string{"registry mkdir", "registry upload"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) { testLocalMCPSyncRuntimeError(t, test) })
	}
}

func testLocalMCPSyncRuntimeError(t *testing.T, test localMCPSyncErrorCase) {
	t.Helper()
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)
	t.Setenv("HOME", t.TempDir())
	registryPath := config.MCPServersRegistryPath()
	if test.hasServers {
		writeRegistryFile(t, registryPath, validLocalMCPRegistryYAML())
	}
	runtime := newLocalMCPSyncRuntime(t, "sbx_error", registryPath)
	runtime.tempRoot, runtime.policyOutput = tempRoot, policyCommandOutput(test.policyOutput)
	runtime.failStage, runtime.failErr = test.failStage, errors.New("runtime failed")
	err := (&Manager{Runtime: runtime}).SyncLocalMCP(context.Background(), "sbx_error")
	if err == nil || !strings.Contains(err.Error(), test.wantErr) {
		t.Fatalf("SyncLocalMCP() error = %v, want stage %q", err, test.wantErr)
	}
	if !errors.Is(err, runtime.failErr) {
		t.Fatalf("SyncLocalMCP() error = %v, want wrapped runtime error", err)
	}
	if strings.Contains(err.Error(), testAuthorizationSecret) {
		t.Fatal("SyncLocalMCP() error contains authorization secret")
	}
	if got := runtime.callStages(); !reflect.DeepEqual(got, test.wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, test.wantStages)
	}
	if test.hasServers && len(runtime.snapshotPathsSeen) == 0 {
		t.Fatal("runtime did not observe a registry snapshot before failure")
	}
	assertPathsRemoved(t, runtime.snapshotPathsSeen)
	assertDirectoryEmpty(t, tempRoot)
}

func TestManagerSyncLocalMCPRejectsInvalidRuntimeOutputWithoutLaterCalls(t *testing.T) {
	tests := []struct {
		name         string
		policyOutput openshell.Result
		resolvedIP   string
		wantErr      string
		wantStages   []string
	}{
		{
			name:         "empty policy output",
			policyOutput: openshell.Result{Stdout: "Version: 1\n---\n"},
			wantErr:      "read local MCP policy: empty policy output",
			wantStages:   []string{"policy read"},
		},
		{
			name:         "malformed policy output",
			policyOutput: policyCommandOutput("version: [\n"),
			wantErr:      "reconcile local MCP policy",
			wantStages:   []string{"policy read"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tempRoot := t.TempDir()
			t.Setenv("TMPDIR", tempRoot)
			registryPath := writeLocalMCPRegistry(t, validLocalMCPRegistryYAML())
			runtime := newLocalMCPSyncRuntime(t, "sbx_output", registryPath)
			runtime.tempRoot = tempRoot
			runtime.policyOutput = test.policyOutput
			if test.resolvedIP != "" {
				runtime.resolvedIP = test.resolvedIP
			}
			manager := &Manager{Runtime: runtime}

			err := manager.SyncLocalMCP(context.Background(), "sbx_output")
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("SyncLocalMCP() error = %v, want stage %q", err, test.wantErr)
			}
			if strings.Contains(err.Error(), testAuthorizationSecret) {
				t.Fatal("SyncLocalMCP() error contains authorization secret")
			}
			if got := runtime.callStages(); !reflect.DeepEqual(got, test.wantStages) {
				t.Fatalf("runtime stages = %#v, want %#v", got, test.wantStages)
			}
			assertPathsRemoved(t, runtime.snapshotPathsSeen)
			assertDirectoryEmpty(t, tempRoot)
		})
	}
}

func TestManagerSyncLocalMCPRejectsNilEntryBeforeRegistryLoad(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	registryPath := config.MCPServersRegistryPath()
	if err := os.MkdirAll(registryPath, 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	tests := []struct {
		name    string
		manager *Manager
		wantErr string
	}{
		{name: "nil receiver", manager: nil, wantErr: "local MCP manager is required"},
		{name: "nil runtime", manager: &Manager{}, wantErr: "sandbox runtime is required"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.manager.SyncLocalMCP(context.Background(), "sbx_nil")
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("SyncLocalMCP() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestManagerSyncLocalMCPRetryConvergesAfterUploadFailure(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)
	registryPath := writeLocalMCPRegistry(t, validLocalMCPRegistryYAML())
	runtime := newLocalMCPSyncRuntime(t, "sbx_retry_upload", registryPath)
	runtime.tempRoot = tempRoot
	runtime.policyOutput = policyCommandOutput("version: 1\nnetwork_policies: {}\n")
	runtime.updatePolicyOnApply = true
	runtime.stageErrors = map[string][]error{"registry upload": {errors.New("first upload failed"), nil}}
	manager := &Manager{Runtime: runtime}

	firstErr := manager.SyncLocalMCP(context.Background(), "sbx_retry_upload")
	if firstErr == nil || !strings.Contains(firstErr.Error(), "upload local MCP registry") {
		t.Fatalf("first SyncLocalMCP() error = %v, want upload failure", firstErr)
	}
	if strings.Contains(firstErr.Error(), testAuthorizationSecret) {
		t.Fatal("first SyncLocalMCP() error contains authorization secret")
	}
	if err := manager.SyncLocalMCP(context.Background(), "sbx_retry_upload"); err != nil {
		t.Fatalf("retry SyncLocalMCP() error = %v", err)
	}

	wantStages := []string{
		"policy read", "policy apply", "registry mkdir", "registry upload",
		"policy read", "registry mkdir", "registry upload",
	}
	if got := runtime.callStages(); !reflect.DeepEqual(got, wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, wantStages)
	}
	if len(runtime.policySetContents) != 1 {
		t.Fatalf("policy apply calls = %d, want 1", len(runtime.policySetContents))
	}
	if len(runtime.uploadSourcePaths) != 2 || runtime.uploadSourcePaths[0] == runtime.uploadSourcePaths[1] {
		t.Fatalf("upload snapshot paths = %#v, want two unique paths", runtime.uploadSourcePaths)
	}
	assertPathsRemoved(t, runtime.snapshotPathsSeen)
	assertDirectoryEmpty(t, tempRoot)
}

func TestManagerSyncLocalMCPRetryConvergesAfterEmptyPolicyApplyFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	registryPath := config.MCPServersRegistryPath()
	runtime := newLocalMCPSyncRuntime(t, "sbx_retry_empty", registryPath)
	runtime.policyOutput = policyCommandOutput(staleLocalMCPPolicyYAML())
	runtime.updatePolicyOnApply = true
	runtime.stageErrors = map[string][]error{"policy apply": {errors.New("first apply failed"), nil}}
	manager := &Manager{Runtime: runtime}

	firstErr := manager.SyncLocalMCP(context.Background(), "sbx_retry_empty")
	if firstErr == nil || !strings.Contains(firstErr.Error(), "apply local MCP policy") {
		t.Fatalf("first SyncLocalMCP() error = %v, want policy apply failure", firstErr)
	}
	if err := manager.SyncLocalMCP(context.Background(), "sbx_retry_empty"); err != nil {
		t.Fatalf("retry SyncLocalMCP() error = %v", err)
	}

	wantStages := []string{
		"registry mkdir", "registry upload", "policy read", "policy apply", "policy apply",
		"registry mkdir", "registry upload", "policy read", "policy apply",
	}
	if got := runtime.callStages(); !reflect.DeepEqual(got, wantStages) {
		t.Fatalf("runtime stages = %#v, want %#v", got, wantStages)
	}
	if len(runtime.policySetContents) != 3 {
		t.Fatalf("policy apply calls = %d, want 3 including rollback", len(runtime.policySetContents))
	}
}

func TestManagerSyncLocalMCPSerializesRegistrySnapshotsForSameSandbox(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	registryPath := config.MCPServersRegistryPath()
	writeRegistryFile(t, registryPath, validLocalMCPRegistryYAML())

	holderCtx, cancelHolder := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelHolder()
	firstRuntime := newBlockingRegistrySyncRuntime()
	firstManager := &Manager{Runtime: firstRuntime}
	firstResult := make(chan error, 1)
	go func() {
		firstResult <- firstManager.SyncLocalMCP(holderCtx, "sbx_serial_sync")
	}()

	select {
	case <-firstRuntime.uploadStarted:
	case err := <-firstResult:
		t.Fatalf("first SyncLocalMCP() returned before registry upload: %v", err)
	case <-holderCtx.Done():
		t.Fatalf("first sync did not reach registry upload: %v", holderCtx.Err())
	}

	writeRegistryFile(t, registryPath, validLocalMCPRegistryYAML()+"    summary: Replacement registration\n")
	secondRuntime := newRegistrySyncRuntime()
	secondManager := &Manager{Runtime: secondRuntime}
	contenderCtx, cancelContender := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := secondManager.SyncLocalMCP(contenderCtx, "sbx_serial_sync")
	cancelContender()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked SyncLocalMCP() error = %v, want deadline exceeded", err)
	}
	if strings.Contains(err.Error(), testAuthorizationSecret) || strings.Contains(err.Error(), testReplacementAuthorization) {
		t.Fatal("blocked SyncLocalMCP() error contains registry credentials")
	}
	if calls := secondRuntime.callCount(); calls != 0 {
		t.Fatalf("blocked second runtime calls = %d, want 0", calls)
	}

	close(firstRuntime.releaseUpload)
	select {
	case err := <-firstResult:
		if err != nil {
			t.Fatalf("first SyncLocalMCP() error = %v", err)
		}
	case <-holderCtx.Done():
		t.Fatalf("first SyncLocalMCP() did not finish: %v", holderCtx.Err())
	}

	retryCtx, cancelRetry := context.WithTimeout(context.Background(), 2*time.Second)
	err = secondManager.SyncLocalMCP(retryCtx, "sbx_serial_sync")
	cancelRetry()
	if err != nil {
		t.Fatalf("post-release SyncLocalMCP() error = %v", err)
	}

	firstUploads := firstRuntime.uploadedRegistries()
	if len(firstUploads) != 1 || !strings.Contains(string(firstUploads[0]), "url: http://host.openshell.internal:8091/mcp") {
		t.Fatal("first sync did not upload its original registry snapshot")
	}
	secondUploads := secondRuntime.uploadedRegistries()
	if len(secondUploads) != 1 {
		t.Fatalf("post-release uploaded registries = %d, want 1", len(secondUploads))
	}
	if !strings.Contains(string(secondUploads[0]), "Replacement registration") {
		t.Fatal("second sync did not load the current registry after waiting")
	}
	if strings.Contains(string(secondUploads[0]), testAuthorizationSecret) {
		t.Fatal("second sync uploaded the stale registry snapshot")
	}
}

func TestSyncLocalMCPRegistryRejectsNilRuntime(t *testing.T) {
	err := syncLocalMCPRegistry(context.Background(), nil, "sbx_nil", "/host/servers.yaml")
	if err == nil || !strings.Contains(err.Error(), "sandbox runtime is required") {
		t.Fatalf("syncLocalMCPRegistry() error = %v, want nil-runtime rejection", err)
	}
}

type localMCPSyncRuntime struct {
	t                   *testing.T
	sandboxID           string
	registryPath        string
	resolveScript       string
	policyOutput        openshell.Result
	resolvedIP          string
	failStage           string
	failErr             error
	tempRoot            string
	afterStage          func(string)
	stageErrors         map[string][]error
	updatePolicyOnApply bool
	calls               [][]string
	policySetContents   []string
	snapshotPathsSeen   []string
	uploadSourcePaths   []string
	uploadContents      [][]byte
	uploadModes         []os.FileMode
}

type registrySyncRuntime struct {
	mu            sync.Mutex
	calls         int
	uploads       [][]byte
	uploadStarted chan struct{}
	releaseUpload chan struct{}
}

func newRegistrySyncRuntime() *registrySyncRuntime {
	return &registrySyncRuntime{}
}

func newBlockingRegistrySyncRuntime() *registrySyncRuntime {
	return &registrySyncRuntime{
		uploadStarted: make(chan struct{}),
		releaseUpload: make(chan struct{}),
	}
}

func (r *registrySyncRuntime) CurrentCompatibility() openshell.Compatibility {
	return openshell.Compatibility{}
}

func (r *registrySyncRuntime) EnsureBinary(context.Context) (string, error) {
	return "", nil
}

func (r *registrySyncRuntime) Run(ctx context.Context, args ...string) (openshell.Result, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	switch {
	case len(args) == 4 && args[0] == "policy" && args[1] == "get" && args[3] == "--base":
		return policyCommandOutput(exactLocalMCPPolicyYAML()), nil
	case len(args) >= 3 && args[0] == "sandbox" && args[1] == "exec" && args[len(args)-3] == "python3":
		return openshell.Result{Stdout: "192.168.7.9\n"}, nil
	case len(args) >= 2 && args[0] == "sandbox" && args[1] == "exec":
		return openshell.Result{}, nil
	case len(args) == 5 && args[0] == "sandbox" && args[1] == "upload":
		content, err := os.ReadFile(args[3])
		if err != nil {
			return openshell.Result{}, fmt.Errorf("read uploaded registry: %w", err)
		}
		r.mu.Lock()
		r.uploads = append(r.uploads, append([]byte(nil), content...))
		r.mu.Unlock()
		if r.uploadStarted != nil {
			close(r.uploadStarted)
			select {
			case <-r.releaseUpload:
			case <-ctx.Done():
				return openshell.Result{}, ctx.Err()
			}
		}
		return openshell.Result{}, nil
	default:
		return openshell.Result{}, fmt.Errorf("unexpected runtime call: %#v", args)
	}
}

func (r *registrySyncRuntime) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *registrySyncRuntime) uploadedRegistries() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	uploads := make([][]byte, len(r.uploads))
	for i := range r.uploads {
		uploads[i] = append([]byte(nil), r.uploads[i]...)
	}
	return uploads
}

func newLocalMCPSyncRuntime(t *testing.T, sandboxID, registryPath string) *localMCPSyncRuntime {
	t.Helper()
	return &localMCPSyncRuntime{
		t:             t,
		sandboxID:     sandboxID,
		registryPath:  registryPath,
		resolveScript: testLocalMCPResolveScript,
		resolvedIP:    "192.168.7.9\n",
	}
}

func (f *localMCPSyncRuntime) CurrentCompatibility() openshell.Compatibility {
	return openshell.Compatibility{}
}

func (f *localMCPSyncRuntime) EnsureBinary(context.Context) (string, error) {
	return "", nil
}

func (f *localMCPSyncRuntime) Run(_ context.Context, args ...string) (openshell.Result, error) {
	f.t.Helper()
	args = append([]string(nil), args...)
	f.calls = append(f.calls, args)
	f.captureRegistrySnapshots()
	stage := f.matchStage(args)
	if stage == "" {
		f.t.Fatalf("unexpected runtime call: %#v", args)
	}
	var policyContent []byte
	if stage == "policy apply" {
		content, err := os.ReadFile(args[3])
		if err != nil {
			f.t.Fatalf("read policy set file: %v", err)
		}
		policyContent = content
		f.policySetContents = append(f.policySetContents, string(content))
	}
	if stage == "registry upload" {
		content, err := os.ReadFile(args[3])
		if err != nil {
			f.t.Fatalf("read registry upload source: %v", err)
		}
		info, err := os.Stat(args[3])
		if err != nil {
			f.t.Fatalf("stat registry upload source: %v", err)
		}
		f.uploadSourcePaths = append(f.uploadSourcePaths, args[3])
		f.uploadContents = append(f.uploadContents, content)
		f.uploadModes = append(f.uploadModes, info.Mode().Perm())
	}

	var result openshell.Result
	switch stage {
	case "policy read":
		result = f.policyOutput
	case "host resolution":
		result = openshell.Result{Stdout: f.resolvedIP}
	}

	var runErr error
	if queued := f.stageErrors[stage]; len(queued) > 0 {
		runErr = queued[0]
		f.stageErrors[stage] = queued[1:]
	} else if stage == f.failStage {
		runErr = f.failErr
	}
	if stage == "policy apply" && runErr == nil && f.updatePolicyOnApply {
		f.policyOutput = policyCommandOutput(string(policyContent))
	}
	if f.afterStage != nil {
		f.afterStage(stage)
	}
	return result, runErr
}

func (f *localMCPSyncRuntime) captureRegistrySnapshots() {
	f.t.Helper()
	if f.tempRoot == "" {
		return
	}
	matches, err := filepath.Glob(filepath.Join(f.tempRoot, "noca-local-mcp-registry-*", "servers.yaml"))
	if err != nil {
		f.t.Fatalf("glob registry snapshots: %v", err)
	}
	for _, match := range matches {
		seen := false
		for _, existing := range f.snapshotPathsSeen {
			if existing == match {
				seen = true
				break
			}
		}
		if !seen {
			f.snapshotPathsSeen = append(f.snapshotPathsSeen, match)
		}
	}
}

func (f *localMCPSyncRuntime) callStages() []string {
	f.t.Helper()
	stages := make([]string, 0, len(f.calls))
	for _, args := range f.calls {
		stage := f.matchStage(args)
		if stage == "" {
			f.t.Fatalf("unmatched recorded runtime call: %#v", args)
		}
		stages = append(stages, stage)
	}
	return stages
}

func (f *localMCPSyncRuntime) matchStage(args []string) string {
	switch {
	case reflect.DeepEqual(args, []string{"policy", "get", f.sandboxID, "--base"}):
		return "policy read"
	case reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", f.sandboxID, "--no-tty", "--timeout", "20", "--", "python3", "-c", f.resolveScript}):
		return "host resolution"
	case f.resolveScript == testLocalMCPResolveScript && reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", f.sandboxID, "--no-tty", "--timeout", "20", "--", "python3", "-c", testLegacyMCPResolveScript}):
		return "host resolution"
	case len(args) == 6 && args[0] == "policy" && args[1] == "set" && args[2] == "--policy" && args[3] != "" && args[4] == "--wait" && args[5] == f.sandboxID:
		return "policy apply"
	case reflect.DeepEqual(args, []string{"sandbox", "exec", "-n", f.sandboxID, "--no-tty", "--timeout", "20", "--", "mkdir", "-p", "/sandbox/.noca/mcp"}):
		return "registry mkdir"
	case len(args) == 5 && args[0] == "sandbox" && args[1] == "upload" && args[2] == f.sandboxID && args[3] != "" && args[4] == sandboxLocalMCPRegistryPath:
		return "registry upload"
	default:
		return ""
	}
}

func writeLocalMCPRegistry(t *testing.T, contents string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	registryPath := config.MCPServersRegistryPath()
	writeRegistryFile(t, registryPath, contents)
	return registryPath
}

func writeRegistryFile(t *testing.T, registryPath, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(registryPath), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(registryPath, []byte(contents), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
}

func validLocalMCPRegistryYAML() string {
	return "servers:\n  documents:\n    url: http://host.openshell.internal:8091/mcp\n"
}

func validLocalMCPRegistryYAMLWithAuthorization(authorization string) string {
	return "servers:\n  documents:\n    url: http://host.openshell.internal:8091/mcp\n    authorization: " + strconv.Quote(authorization) + "\n"
}

func assertPathsRemoved(t *testing.T, paths []string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("snapshot path %q still exists or cannot be checked: %v", path, err)
		}
	}
}

func assertDirectoryEmpty(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatalf("ReadDir(%q) error = %v", path, err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("temporary directory entries = %#v, want none", names)
	}
}

func policyCommandOutput(policy string) openshell.Result {
	return openshell.Result{Stdout: "Version: 1\n---\n" + policy}
}

func staleLocalMCPPolicyYAML() string {
	return `version: 1
network_policies:
  allow_local_mcp:
    name: local-mcp
    endpoints:
      - host: host.openshell.internal
        allowed_ips:
          - 192.168.7.9
        port: 8091
    binaries:
      - path: /usr/local/bin/python3
`
}

func exactLocalMCPPolicyYAML() string {
	return `version: 1
network_policies:
  allow_local_mcp:
    name: local-mcp
    endpoints:
      - host: host.openshell.internal
        port: 8091
    binaries:
      - path: /usr/local/bin/codex*
      - path: /usr/local/lib/node_modules/@openai/codex/bin/codex.js
      - path: /usr/local/bin/python3
      - path: /usr/local/bin/python3.12
`
}
