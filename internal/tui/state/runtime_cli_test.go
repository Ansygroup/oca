// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuntimeCLIProvisionSandboxUsesBackend(t *testing.T) {
	var created atomic.Bool
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			if !created.Load() {
				return LifecycleSnapshot{}, nil
			}
			return LifecycleSnapshot{Sandboxes: []Sandbox{{
				ID: "sbx-live", Name: "sbx-live", Region: "local", Image: "noca-ubuntu-24.04",
				Gateway: "openshell", State: SandboxReady, CreatedAt: time.Now().UTC(),
			}}}, nil
		},
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.create" {
				t.Fatalf("operation ID = %q, want sandbox.create", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "sandbox create --name demo-sandbox" {
				t.Fatalf("operation args = %q", got)
			}
			progress("backend progress")
			created.Store(true)
			return OperationResult{Output: []byte(`{"sandbox":{"id":"sbx-live","state":"ready","sandbox_package":"noca-ubuntu-24.04","openshell_version":"test"}}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.ProvisionSandbox("demo-sandbox", "local", "")

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, sb := range s.Sandboxes {
			if sb.ID == "sbx-live" && sb.State == SandboxReady {
				return true
			}
		}
		return false
	})

	snap := runtime.Snapshot()
	if !logContains(snap.Logs, "backend progress") {
		t.Fatalf("logs did not include backend progress: %#v", snap.Logs)
	}
	if !logContainsForSandbox(snap.Logs, "backend progress", "sbx-live") {
		t.Fatalf("logs did not remap backend progress to final sandbox id: %#v", snap.Logs)
	}
}

func TestRuntimeCLIProvisionSandboxFailureRemainsVisible(t *testing.T) {
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			return LifecycleSnapshot{}, nil
		},
		operationFn: func(context.Context, Operation, ProgressFunc) (OperationResult, error) {
			return OperationResult{}, errors.New("openshell create failed")
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	pendingID := runtime.ProvisionSandbox("demo-sandbox", "local", "")

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, sb := range s.Sandboxes {
			if sb.ID == pendingID && sb.State == SandboxFailed && strings.Contains(sb.LastError, "openshell create failed") {
				return s.DefaultSbx == pendingID
			}
		}
		return false
	})

	runtime.refreshOnce(context.Background())
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, sb := range s.Sandboxes {
			if sb.ID == pendingID && sb.State == SandboxFailed {
				return true
			}
		}
		return false
	})
}

func TestRefreshClearsStaleDefaultSandbox(t *testing.T) {
	runtime := NewEmptyRuntime()
	runtime.snap.DefaultSbx = "sbx-missing"
	runtime.applyLifecycleSnapshot(LifecycleSnapshot{})

	if runtime.snap.DefaultSbx != "" {
		t.Fatalf("DefaultSbx = %q, want cleared", runtime.snap.DefaultSbx)
	}
}

func TestRuntimeRunOperationUsesBackend(t *testing.T) {
	var actionRan atomic.Bool
	var refreshed atomic.Bool
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			if actionRan.Load() {
				refreshed.Store(true)
				return LifecycleSnapshot{Router: "refreshed"}, nil
			}
			return LifecycleSnapshot{}, nil
		},
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.pause" {
				t.Fatalf("operation ID = %q, want sandbox.pause", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "sandbox pause sbx-live" {
				t.Fatalf("operation args = %q", got)
			}
			progress("pause progress")
			actionRan.Store(true)
			return OperationResult{Output: []byte(`{"sandbox_id":"sbx-live","state":"paused"}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.RunOperation(Operation{
		ID:             "sandbox.pause",
		Args:           []string{"sandbox", "pause", "sbx-live"},
		JSON:           true,
		Source:         SourceSandboxMgr,
		Fields:         map[string]string{"sbx": "sbx-live"},
		StartMessage:   "sandbox pause requested",
		SuccessMessage: "sandbox pause completed",
		RefreshAfter:   true,
	})

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return refreshed.Load() &&
			logContains(s.Logs, "sandbox pause requested") &&
			logContains(s.Logs, "pause progress") &&
			logContains(s.Logs, "sandbox pause completed")
	})
}

func TestCLIBackendRunOperationPassesStdin(t *testing.T) {
	recorder := &stdinCommandRecorder{}
	backend := &CLIBackend{Commands: recorder}

	_, err := backend.RunOperation(context.Background(), Operation{
		ID:    "vm.add",
		Args:  []string{"vm", "add", "--password-stdin"},
		JSON:  true,
		Stdin: "secret\n",
	}, nil)
	if err != nil {
		t.Fatalf("RunOperation() error = %v", err)
	}
	if recorder.stdin != "secret\n" {
		t.Fatalf("stdin = %q, want secret newline", recorder.stdin)
	}
	if got := strings.Join(recorder.args, " "); got != "--output json vm add --password-stdin" {
		t.Fatalf("args = %q, want JSON vm add args", got)
	}
}

func TestSubprocessCommandRunnerPassesStdinToProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cat is not available on Windows")
	}
	runner := subprocessCommandRunner{Binary: "cat"}

	out, err := runner.RunWithStdin(context.Background(), nil, "secret with spaces\n")
	if err != nil {
		t.Fatalf("RunWithStdin() error = %v", err)
	}
	if string(out) != "secret with spaces\n" {
		t.Fatalf("stdout = %q, want stdin echoed", string(out))
	}
}

func TestFetchSandboxLogUsesCLICommand(t *testing.T) {
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.log" {
				t.Fatalf("operation ID = %q, want sandbox.log", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "sandbox log sbx-live --tail 80" {
				t.Fatalf("operation args = %q", got)
			}
			if op.Fields["sbx"] != "sbx-live" {
				t.Fatalf("operation fields = %#v, want sbx-live", op.Fields)
			}
			return OperationResult{Output: []byte("first log\nsecond log\n")}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.FetchSandboxLog("sbx-live")

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return logContainsForSandbox(s.Logs, "first log", "sbx-live") &&
			logContainsForSandbox(s.Logs, "second log", "sbx-live")
	})
}

func TestRefreshReplacesPendingSandboxWithLiveRecord(t *testing.T) {
	runtime := NewEmptyRuntime()
	pendingAt := time.Now().Add(-5 * time.Second).UTC()
	runtime.sbOps["sbx-pending-3eaa"] = struct{}{}
	runtime.snap.DefaultSbx = "sbx-pending-3eaa"
	runtime.snap.Sandboxes = []Sandbox{{
		ID:           "sbx-pending-3eaa",
		Name:         "sbx-pending-3eaa",
		State:        SandboxProvisioning,
		CreatedAt:    pendingAt,
		StateEntered: pendingAt,
	}}
	runtime.snap.Logs = []LogLine{{
		Time:   pendingAt,
		Level:  LogInfo,
		Source: SourceSandboxMgr,
		Msg:    "sandbox create requested from TUI",
		Fields: map[string]string{"sbx": "sbx-pending-3eaa"},
	}}

	runtime.applyLifecycleSnapshot(LifecycleSnapshot{Sandboxes: []Sandbox{{
		ID:           "sbx-live-1234",
		Name:         "sbx-live-1234",
		State:        SandboxReady,
		CreatedAt:    pendingAt.Add(3 * time.Second),
		StateEntered: pendingAt.Add(3 * time.Second),
	}}})

	if len(runtime.snap.Sandboxes) != 1 || runtime.snap.Sandboxes[0].ID != "sbx-live-1234" {
		t.Fatalf("Sandboxes = %#v, want only refreshed live sandbox", runtime.snap.Sandboxes)
	}
	if runtime.snap.DefaultSbx != "sbx-live-1234" {
		t.Fatalf("DefaultSbx = %q, want live sandbox", runtime.snap.DefaultSbx)
	}
	if _, ok := runtime.sbOps["sbx-pending-3eaa"]; ok {
		t.Fatalf("pending sandbox op was not cleared")
	}
	if got := runtime.snap.Logs[0].Fields["sbx"]; got != "sbx-live-1234" {
		t.Fatalf("log sandbox field = %q, want remapped live id", got)
	}
}

func TestRefreshKeepsPendingSandboxWhenLiveRecordPredatesIt(t *testing.T) {
	runtime := NewEmptyRuntime()
	pendingAt := time.Now().Add(-5 * time.Second).UTC()
	runtime.sbOps["sbx-pending-3eaa"] = struct{}{}
	runtime.snap.Sandboxes = []Sandbox{{
		ID:           "sbx-pending-3eaa",
		Name:         "demo",
		State:        SandboxProvisioning,
		CreatedAt:    pendingAt,
		StateEntered: pendingAt,
	}}

	runtime.applyLifecycleSnapshot(LifecycleSnapshot{Sandboxes: []Sandbox{{
		ID:           "sbx-old",
		Name:         "demo",
		State:        SandboxReady,
		CreatedAt:    pendingAt.Add(-time.Hour),
		StateEntered: pendingAt.Add(-time.Hour),
	}}})

	if len(runtime.snap.Sandboxes) != 2 {
		t.Fatalf("Sandboxes = %#v, want live old sandbox plus pending row", runtime.snap.Sandboxes)
	}
	if runtime.snap.Sandboxes[0].ID != "sbx-old" || runtime.snap.Sandboxes[1].ID != "sbx-pending-3eaa" {
		t.Fatalf("Sandboxes = %#v, want old live first and pending second", runtime.snap.Sandboxes)
	}
}

func TestRuntimeCLICreateVMUsesBackend(t *testing.T) {
	var created atomic.Bool
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			if !created.Load() {
				return LifecycleSnapshot{}, nil
			}
			return LifecycleSnapshot{BYOVMs: []BYOVM{{
				ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
				SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"computer_use", "browser_use", "terminal_use"},
				LastSeen: time.Now().UTC(),
			}}}, nil
		},
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			created.Store(true)
			if op.ID != "vm.create" {
				t.Fatalf("operation ID = %q, want vm.create", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "vm create" {
				t.Fatalf("operation args = %q", got)
			}
			return OperationResult{Output: []byte(`{"vm":{"id":"vm-live","display_name":"vm-live","address":"192.168.64.10","port":22,"username":"ubuntu","status":"ready"}}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.CreateVM(VMCreateRequest{})

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, target := range s.BYOVMs {
			if target.ID == "vm-live" && target.SSH == SSHUp && target.Agent == AgentInstalled {
				return true
			}
		}
		return false
	})
}

func TestRuntimeCLIDownVMUsesBackend(t *testing.T) {
	var down atomic.Bool
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			if down.Load() {
				return LifecycleSnapshot{}, nil
			}
			return LifecycleSnapshot{BYOVMs: []BYOVM{{
				ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
				SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"computer_use", "browser_use", "terminal_use"},
				LastSeen: time.Now().UTC(),
			}}}, nil
		},
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "vm.down" {
				t.Fatalf("operation ID = %q, want vm.down", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "vm destroy vm-live" {
				t.Fatalf("operation args = %q", got)
			}
			progress("backend down progress")
			down.Store(true)
			return OperationResult{Output: []byte(`{"down":true}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasTarget(s, "vm-live")
	})

	runtime.DownVM("vm-live")

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return !snapshotHasTarget(s, "vm-live")
	})
	if !logContains(runtime.Snapshot().Logs, "backend down progress") {
		t.Fatalf("logs did not include backend progress: %#v", runtime.Snapshot().Logs)
	}
}

func TestVMCommandActionsUseOperationRunner(t *testing.T) {
	seen := make(chan string, 3)
	dashboardURL := "http://127.0.0.1:3847/?bootstrap=test"
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			seen <- strings.Join(op.Args, " ")
			if op.Kind == OperationVMDashboard {
				progress(dashboardURL)
			}
			return OperationResult{Output: []byte("ok\n")}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.ListVMs()
	runtime.RemoveVM("vm-live")
	runtime.OpenVMDashboard()

	want := map[string]bool{
		"vm list":           false,
		"vm remove vm-live": false,
		"vm dashboard":      false,
	}
	deadline := time.After(2 * time.Second)
	for range want {
		select {
		case got := <-seen:
			if _, ok := want[got]; !ok {
				t.Fatalf("unexpected operation args %q", got)
			}
			want[got] = true
		case <-deadline:
			t.Fatalf("timed out waiting for VM operations; seen = %#v", want)
		}
	}
	for args, ok := range want {
		if !ok {
			t.Fatalf("missing operation args %q", args)
		}
	}
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return s.VMDashboardURL == dashboardURL
	})
}

func TestRuntimeCLIBindVMUsesBackend(t *testing.T) {
	var bound atomic.Bool
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			snap := LifecycleSnapshot{
				Sandboxes: []Sandbox{{
					ID: "sbx-live", Name: "sbx-live", State: SandboxReady,
				}},
				BYOVMs: []BYOVM{{
					ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
					SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use"},
				}},
			}
			if bound.Load() {
				snap.Bindings = []Binding{{
					SandboxID: "sbx-live",
					VMID:      "vm-live",
					Role:      RoleTerminal,
					Since:     time.Now().UTC(),
					Status:    BindingPending,
				}}
			}
			return snap, nil
		},
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.link" {
				t.Fatalf("operation ID = %q, want sandbox.link", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "sandbox link sbx-live vm-live" {
				t.Fatalf("operation args = %q", got)
			}
			progress("backend bind progress")
			bound.Store(true)
			return OperationResult{Output: []byte(`{"bindings":[{"sandbox_id":"sbx-live","vm_id":"vm-live","role":"terminal"}]}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasTarget(s, "vm-live")
	})

	runtime.Bind("sbx-live", "vm-live", RoleTerminal)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasBinding(s, "sbx-live", "vm-live", RoleTerminal)
	})
	waitForLogContains(t, runtime, "backend bind progress")
}

func TestRuntimeExpandsCLISandboxLinkAcrossSupportedVMRoles(t *testing.T) {
	runtime := NewEmptyRuntime()
	since := time.Now().UTC()
	runtime.applyLifecycleSnapshot(LifecycleSnapshot{
		Sandboxes: []Sandbox{{
			ID: "sbx-live", Name: "sbx-live", State: SandboxReady,
		}},
		BYOVMs: []BYOVM{{
			ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
			SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use", "browser_use", "computer_use"},
		}},
		Bindings: []Binding{{
			SandboxID: "sbx-live",
			VMID:      "vm-live",
			Role:      RoleTerminal,
			Since:     since,
			Status:    BindingActive,
		}},
	})

	for _, role := range []BindingRole{RoleTerminal, RoleBrowser, RoleCUA} {
		if !snapshotHasBinding(runtime.snap, "sbx-live", "vm-live", role) {
			t.Fatalf("Bindings = %#v, want expanded %s binding", runtime.snap.Bindings, role)
		}
	}
}

func TestRuntimeCLIBindExpandsSingleSandboxLinkAcrossSupportedRoles(t *testing.T) {
	var bound atomic.Bool
	seen := make(chan string, 1)
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			snap := LifecycleSnapshot{
				Sandboxes: []Sandbox{{
					ID: "sbx-live", Name: "sbx-live", State: SandboxReady,
				}},
				BYOVMs: []BYOVM{{
					ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
					SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use", "browser_use", "computer_use"},
				}},
			}
			if bound.Load() {
				snap.Bindings = []Binding{{
					SandboxID: "sbx-live",
					VMID:      "vm-live",
					Role:      RoleTerminal,
					Since:     time.Now().UTC(),
					Status:    BindingActive,
				}}
			}
			return snap, nil
		},
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.link" {
				t.Fatalf("operation ID = %q, want sandbox.link", op.ID)
			}
			seen <- strings.Join(op.Args, " ")
			progress("backend bind progress")
			bound.Store(true)
			return OperationResult{Output: []byte(`{"bindings":[{"sandbox_id":"sbx-live","vm_id":"vm-live","role":"terminal"}]}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasTarget(s, "vm-live")
	})

	runtime.Bind("sbx-live", "vm-live", RoleBrowser)

	select {
	case got := <-seen:
		if got != "sandbox link sbx-live vm-live" {
			t.Fatalf("operation args = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sandbox link operation")
	}
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasBinding(s, "sbx-live", "vm-live", RoleTerminal) &&
			snapshotHasBinding(s, "sbx-live", "vm-live", RoleBrowser) &&
			snapshotHasBinding(s, "sbx-live", "vm-live", RoleCUA)
	})
}

func TestRuntimeCLIUnbindClearsSingleSandboxLinkAcrossRoles(t *testing.T) {
	var unbound atomic.Bool
	seen := make(chan string, 1)
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			snap := LifecycleSnapshot{
				Sandboxes: []Sandbox{{
					ID: "sbx-live", Name: "sbx-live", State: SandboxReady,
				}},
				BYOVMs: []BYOVM{{
					ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
					SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use", "browser_use", "computer_use"},
				}},
			}
			if !unbound.Load() {
				snap.Bindings = []Binding{{
					SandboxID: "sbx-live",
					VMID:      "vm-live",
					Role:      RoleTerminal,
					Since:     time.Now().UTC(),
					Status:    BindingActive,
				}}
			}
			return snap, nil
		},
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.unlink" {
				t.Fatalf("operation ID = %q, want sandbox.unlink", op.ID)
			}
			seen <- strings.Join(op.Args, " ")
			progress("backend unbind progress")
			unbound.Store(true)
			return OperationResult{Output: []byte(`{"unlinked":true}`)}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasBinding(s, "sbx-live", "vm-live", RoleTerminal) &&
			snapshotHasBinding(s, "sbx-live", "vm-live", RoleBrowser) &&
			snapshotHasBinding(s, "sbx-live", "vm-live", RoleCUA)
	})

	runtime.Unbind("sbx-live", "vm-live", RoleBrowser)

	select {
	case got := <-seen:
		if got != "sandbox unlink sbx-live" {
			t.Fatalf("operation args = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sandbox unlink operation")
	}
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, binding := range s.Bindings {
			if binding.SandboxID == "sbx-live" {
				return false
			}
		}
		return true
	})
}

func TestRuntimeCLIBindFailureRefreshesLifecycleSnapshot(t *testing.T) {
	var refreshes atomic.Int32
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			refreshes.Add(1)
			return LifecycleSnapshot{
				Sandboxes: []Sandbox{{
					ID: "sbx-live", Name: "sbx-live", State: SandboxReady,
				}},
				BYOVMs: []BYOVM{{
					ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
					SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use"},
				}},
			}, nil
		},
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.link" {
				t.Fatalf("operation ID = %q, want sandbox.link", op.ID)
			}
			return OperationResult{}, errors.New("backend link failed")
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasTarget(s, "vm-live")
	})
	before := refreshes.Load()

	runtime.Bind("sbx-live", "vm-live", RoleTerminal)
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return refreshes.Load() > before && !snapshotHasBinding(s, "sbx-live", "vm-live", RoleTerminal)
	})
}

func TestRuntimeCLIUnbindFailureRefreshesLifecycleSnapshot(t *testing.T) {
	var refreshes atomic.Int32
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			refreshes.Add(1)
			return LifecycleSnapshot{
				Sandboxes: []Sandbox{{
					ID: "sbx-live", Name: "sbx-live", State: SandboxReady,
				}},
				BYOVMs: []BYOVM{{
					ID: "vm-live", Name: "vm-live", Host: "192.168.64.10", Port: 22, User: "ubuntu",
					SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use"},
				}},
				Bindings: []Binding{{
					SandboxID: "sbx-live",
					VMID:      "vm-live",
					Role:      RoleTerminal,
					Since:     time.Now().UTC(),
					Status:    BindingActive,
				}},
			}, nil
		},
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.unlink" {
				t.Fatalf("operation ID = %q, want sandbox.unlink", op.ID)
			}
			return OperationResult{}, errors.New("backend unlink failed")
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return snapshotHasBinding(s, "sbx-live", "vm-live", RoleTerminal)
	})
	before := refreshes.Load()

	runtime.Unbind("sbx-live", "vm-live", RoleTerminal)
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return refreshes.Load() > before && snapshotHasBinding(s, "sbx-live", "vm-live", RoleTerminal)
	})
}

func TestRuntimeCLISandboxEditUsesBackend(t *testing.T) {
	seen := make(chan string, 1)
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			if op.ID != "sandbox.edit" {
				t.Fatalf("operation ID = %q, want sandbox.edit", op.ID)
			}
			progress("backend edit progress")
			seen <- strings.Join(op.Args, " ")
			return OperationResult{Output: []byte("updated\n")}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.EditSandbox("sbx-live", SandboxEditRequest{Lite: "on", Parser: "on"})

	select {
	case got := <-seen:
		if got != "sandbox edit sbx-live --lite on --parser" {
			t.Fatalf("operation args = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sandbox edit operation")
	}
	waitForLogContains(t, runtime, "backend edit progress")
}

func TestSandboxEditOperationParserFlagShapes(t *testing.T) {
	cases := []struct {
		name string
		req  SandboxEditRequest
		want string
	}{
		{
			name: "parser_on_emits_parser",
			req:  SandboxEditRequest{Parser: "on"},
			want: "sandbox edit sbx-1 --parser",
		},
		{
			name: "parser_off_emits_no_parser",
			req:  SandboxEditRequest{Parser: "off"},
			want: "sandbox edit sbx-1 --no-parser",
		},
		{
			name: "parser_blank_emits_no_parser_flag",
			req:  SandboxEditRequest{Parser: ""},
			want: "sandbox edit sbx-1",
		},
		{
			name: "parser_invalid_value_emits_no_flag",
			req:  SandboxEditRequest{Parser: "maybe"},
			want: "sandbox edit sbx-1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			op := sandboxEditOperation("sbx-1", tc.req)
			if got := strings.Join(op.Args, " "); got != tc.want {
				t.Fatalf("args = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRuntimeCLIStartTaskStreamsBackendEventsAndCompletes(t *testing.T) {
	recorder := &streamingTaskRecorder{t: t, statusReturns: []string{`{"state":"running"}`, `{"state":"completed"}`}}
	backend := &fakeRuntimeBackend{operationFn: recorder.runOperation}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	runtime.SetTaskPollInterval(25 * time.Millisecond) // keep the test snappy
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runID := runtime.StartTask(TaskRunRequest{
		SandboxID: "sbx-live",
		Prompt:    "check desktop",
	})
	ch := runtime.BridgeEvents(runID)
	if ch == nil {
		t.Fatalf("BridgeEvents(%q) = nil, want live channel", runID)
	}
	seen := collectBridgeEvents(t, runtime, ch)
	if len(seen) < 4 {
		t.Fatalf("events len = %d, want >= 4: %#v", len(seen), seen)
	}
	last := seen[len(seen)-1]
	if last.Kind != "task.completed" || !last.Terminal || last.ExitCode != 0 {
		t.Fatalf("terminal event = %#v, want task.completed (terminal, exit 0)", last)
	}

	gotStartArgs, gotStatus := recorder.snapshot()
	const prefix = "task start sbx-live --task-id "
	const suffix = " --query check desktop"
	if !strings.HasPrefix(gotStartArgs, prefix) || !strings.HasSuffix(gotStartArgs, suffix) {
		t.Fatalf("task.start args = %q, want %q + <task-id> + %q", gotStartArgs, prefix, suffix)
	}
	if gotStatus < 2 {
		t.Fatalf("task.status was called %d times, want at least 2 (running -> completed)", gotStatus)
	}

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, task := range s.Tasks {
			if task.RunID == runID {
				return task.Status == TaskDone && task.ExitCode == 0
			}
		}
		return false
	})
	logs := runtime.Snapshot().Logs
	assertTaskLogsContain(t, logs, []string{"preflight ok", "tool result"})
}

type streamingTaskRecorder struct {
	t             *testing.T
	mu            sync.Mutex
	statusReturns []string
	statusIndex   int
	startArgs     string
	statusCalls   int
}

func (r *streamingTaskRecorder) runOperation(ctx context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
	if err := ctx.Err(); err != nil {
		return OperationResult{}, err
	}
	switch op.ID {
	case "task.start":
		r.mu.Lock()
		r.startArgs = strings.Join(op.Args, " ")
		r.mu.Unlock()
		progress("preflight ok")
		progress("tool result")
		return OperationResult{}, nil
	case "task.status":
		return r.nextStatus(), nil
	default:
		r.t.Fatalf("unexpected operation ID = %q", op.ID)
		return OperationResult{}, nil
	}
}

func (r *streamingTaskRecorder) nextStatus() OperationResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statusCalls++
	payload := r.statusReturns[r.statusIndex]
	if r.statusIndex < len(r.statusReturns)-1 {
		r.statusIndex++
	}
	return OperationResult{Output: []byte(payload)}
}

func (r *streamingTaskRecorder) snapshot() (string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.startArgs, r.statusCalls
}

func collectBridgeEvents(t *testing.T, runtime *Runtime, events <-chan BridgeEvent) []BridgeEvent {
	t.Helper()
	var seen []BridgeEvent
	deadline := time.After(3 * time.Second)
	for events != nil {
		select {
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			seen = append(seen, event)
		case <-deadline:
			t.Fatalf("timed out waiting for bridge close; events=%#v snapshot=%#v", seen, runtime.Snapshot())
		}
	}
	return seen
}

func assertTaskLogsContain(t *testing.T, logs []LogLine, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !logContains(logs, want) {
			t.Fatalf("task logs missing streamed event %q: %#v", want, logs)
		}
	}
}

func TestRuntimeCLIStartTaskMapsHarnessFailedToTaskFailed(t *testing.T) {
	backend := &fakeRuntimeBackend{
		operationFn: func(ctx context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			switch op.ID {
			case "task.start":
				return OperationResult{}, nil
			case "task.status":
				return OperationResult{Output: []byte(`{"state":"failed"}`)}, nil
			default:
				t.Fatalf("unexpected operation ID = %q", op.ID)
				return OperationResult{}, nil
			}
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	runtime.SetTaskPollInterval(25 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runID := runtime.StartTask(TaskRunRequest{SandboxID: "sbx-live", Prompt: "broken task"})
	ch := runtime.BridgeEvents(runID)
	if ch == nil {
		t.Fatalf("BridgeEvents(%q) = nil", runID)
	}

	var last BridgeEvent
	deadline := time.After(3 * time.Second)
	for ch != nil {
		select {
		case evt, ok := <-ch:
			if !ok {
				ch = nil
				continue
			}
			last = evt
		case <-deadline:
			t.Fatalf("timed out waiting for terminal event; last=%#v", last)
		}
	}
	if last.Kind != "task.failed" || !last.Terminal || last.ExitCode != 1 {
		t.Fatalf("terminal event = %#v, want task.failed (terminal, exit 1)", last)
	}
}

func TestRuntimeCLIAbortInvokesTaskStop(t *testing.T) {
	var mu sync.Mutex
	var seenOps []string
	releaseStatus := make(chan struct{})
	gotStop := make(chan struct{}, 1)
	backend := abortTestBackend(t, &mu, &seenOps, releaseStatus, gotStop)
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	runtime.SetTaskPollInterval(25 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runID := runtime.StartTask(TaskRunRequest{SandboxID: "sbx-live", Prompt: "long-running"})
	ch := runtime.BridgeEvents(runID)
	if ch == nil {
		t.Fatalf("BridgeEvents(%q) = nil", runID)
	}

	// Give the runtime a moment to register the live task before Abort
	// so sandboxIDForRunID can resolve the sandbox id.
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, task := range s.Tasks {
			if task.RunID == runID {
				return true
			}
		}
		return false
	})

	runtime.Abort(runID)

	select {
	case <-gotStop:
	case <-time.After(2 * time.Second):
		mu.Lock()
		got := append([]string{}, seenOps...)
		mu.Unlock()
		t.Fatalf("Abort did not invoke task.stop within 2s; ops seen: %v", got)
	}

	// Unblock any in-flight status calls so the bridge drains cleanly.
	close(releaseStatus)

	last := awaitTerminalBridgeEvent(t, ch)
	if last.Kind != "task.canceled" || last.ExitCode != 130 {
		t.Fatalf("terminal event = %#v, want task.canceled (exit 130)", last)
	}
}

func abortTestBackend(t *testing.T, mu *sync.Mutex, seenOps *[]string, releaseStatus <-chan struct{}, gotStop chan<- struct{}) *fakeRuntimeBackend {
	t.Helper()
	return &fakeRuntimeBackend{operationFn: func(ctx context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
		mu.Lock()
		*seenOps = append(*seenOps, op.ID)
		mu.Unlock()
		switch op.ID {
		case "task.start":
			return OperationResult{}, nil
		case "task.status":
			select {
			case <-releaseStatus:
				return OperationResult{Output: []byte(`{"state":"running"}`)}, nil
			case <-ctx.Done():
				return OperationResult{}, ctx.Err()
			}
		case "task.stop":
			select {
			case gotStop <- struct{}{}:
			default:
			}
			return OperationResult{}, nil
		default:
			t.Fatalf("unexpected operation ID = %q", op.ID)
			return OperationResult{}, nil
		}
	}}
}

func awaitTerminalBridgeEvent(t *testing.T, ch <-chan BridgeEvent) BridgeEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var last BridgeEvent
	for ch != nil {
		select {
		case event, ok := <-ch:
			if !ok {
				ch = nil
				continue
			}
			last = event
		case <-deadline:
			t.Fatalf("timed out waiting for terminal event; last=%#v", last)
		}
	}
	return last
}

func TestRuntimeCLIExternalStopWithPausedStoppedStatusEndsTask(t *testing.T) {
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			switch op.ID {
			case "task.start":
				return OperationResult{}, nil
			case "task.status":
				return OperationResult{Output: []byte(`{"state":"paused","reason":"stopped"}`)}, nil
			default:
				t.Fatalf("unexpected operation ID = %q", op.ID)
				return OperationResult{}, nil
			}
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	runtime.SetTaskPollInterval(25 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runID := runtime.StartTask(TaskRunRequest{SandboxID: "sbx-live", Prompt: "long-running"})

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, task := range s.Tasks {
			if task.RunID == runID {
				return task.Status == TaskCanceled
			}
		}
		return false
	})
}

func TestRuntimeCLITerminationActionsIgnoreCompletedTask(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(*Runtime, string)
	}{
		{name: "abort", act: func(r *Runtime, runID string) { r.Abort(runID) }},
		{name: "kill", act: func(r *Runtime, runID string) { r.Kill(runID) }},
		{name: "timeout", act: func(r *Runtime, runID string) { r.Timeout(runID) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := make(chan string, 2)
			backend := &fakeRuntimeBackend{
				operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
					ops <- op.ID
					return OperationResult{}, nil
				},
			}
			runtime := NewRuntime(RuntimeOptions{backend: backend})
			endedAt := time.Now().UTC()
			const runID = "run_done"

			runtime.mu.Lock()
			runtime.snap.Tasks = []Task{{
				RunID:     runID,
				SandboxID: "sbx-live",
				Status:    TaskDone,
				Phase:     "terminal",
				EndedAt:   &endedAt,
				ExitCode:  0,
			}}
			runtime.mu.Unlock()

			tc.act(runtime, runID)

			select {
			case op := <-ops:
				t.Fatalf("%s invoked %s for completed task", tc.name, op)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func TestRuntimeCLISetTaskPollIntervalClampsToBounds(t *testing.T) {
	runtime := NewRuntime(RuntimeOptions{backend: &fakeRuntimeBackend{}})
	runtime.SetTaskPollInterval(1 * time.Millisecond)
	if got := runtime.TaskPollInterval(); got != TaskPollIntervalMin {
		t.Fatalf("lower clamp: got %v, want %v", got, TaskPollIntervalMin)
	}
	runtime.SetTaskPollInterval(10 * time.Minute)
	if got := runtime.TaskPollInterval(); got != TaskPollIntervalMax {
		t.Fatalf("upper clamp: got %v, want %v", got, TaskPollIntervalMax)
	}
	runtime.SetTaskPollInterval(2 * time.Second)
	if got := runtime.TaskPollInterval(); got != 2*time.Second {
		t.Fatalf("midrange: got %v, want 2s", got)
	}
}

func TestRouterRestartOperationUsesRestartCommand(t *testing.T) {
	op := routerActionOperation("restart")
	steps := op.EffectiveSteps()
	if len(steps) != 1 {
		t.Fatalf("restart steps = %#v, want one step", steps)
	}
	if got := strings.Join(steps[0].Args, " "); got != "router restart" {
		t.Fatalf("restart args = %q, want router restart", got)
	}
}

func TestRouterRouteTestOperationRefreshesTelemetry(t *testing.T) {
	op := routerRouteTestOperation("noca/planning")
	if !op.RefreshAfter {
		t.Fatalf("router route test must refresh after probing so live traffic appears")
	}
}

func TestRuntimeRouteTestRecordsLocalTelemetry(t *testing.T) {
	const alias = "noca/general"
	backend := &fakeRuntimeBackend{
		refreshFn: func(context.Context) (LifecycleSnapshot, error) {
			return LifecycleSnapshot{
				Routes: []Route{{
					Alias:      alias,
					ProviderID: ProviderKind("nvidia-prod"),
					Model:      "anthropic/bedrock-claude-opus-4-6",
				}},
			}, nil
		},
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			if op.ID != "router.route.test" {
				t.Fatalf("operation ID = %q, want router.route.test", op.ID)
			}
			if got := strings.Join(op.Args, " "); got != "router route test "+alias {
				t.Fatalf("operation args = %q, want route test args", got)
			}
			return OperationResult{}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.TestRoute(alias)

	hasRouteTelemetry := func(s Snapshot) bool {
		if len(s.Recent) == 0 || s.Recent[len(s.Recent)-1].Alias != alias {
			return false
		}
		if s.Recent[len(s.Recent)-1].LatMS <= 0 {
			return false
		}
		samples := s.RouteMetrics[alias]
		return len(samples) > 0 && samples[len(samples)-1].ReqS > 0 && samples[len(samples)-1].P50 > 0
	}
	waitForSnapshot(t, runtime, hasRouteTelemetry)

	runtime.refreshOnce(ctx)
	waitForSnapshot(t, runtime, hasRouteTelemetry)
}

func TestSubprocessCommandRunnerUsesNOCABranding(t *testing.T) {
	_, err := subprocessCommandRunner{}.Run(context.Background(), nil, "status")
	if err == nil {
		t.Fatal("Run() error = nil, want missing binary error")
	}
	if !strings.Contains(err.Error(), "noca") {
		t.Fatalf("error = %q, want noca branding", err.Error())
	}
}

func TestRunCLIJSONUsesNOCABranding(t *testing.T) {
	backend := &CLIBackend{Commands: staticCommandRunner{output: []byte("NAME TYPE\n")}}
	var out struct{}
	err := backend.runCLIJSON(context.Background(), nil, &out, "router", "provider", "list")
	if err == nil {
		t.Fatal("runCLIJSON() error = nil, want decode error")
	}
	if !strings.Contains(err.Error(), "noca") {
		t.Fatalf("error = %q, want noca branding", err.Error())
	}
}

func TestCLIBackendRefreshUsesVersionCommandForBuild(t *testing.T) {
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json sandbox list":         []byte(`{"sandboxes":[],"bindings":[]}`),
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":true,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[]}`),
			"version":                            []byte("noca 0.3.7 (commit: abc1234, built: 2026-05-20T00:00:00Z)\n"),
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if snap.Build != "0.3.7" {
		t.Fatalf("Build = %q, want 0.3.7", snap.Build)
	}
}

func TestCLIBackendRefreshTreatsNoActiveGatewayAsEmptySandboxList(t *testing.T) {
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":true,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[]}`),
			"version":                            []byte("noca 0.3.7\n"),
		},
		errors: map[string]error{
			"--output json sandbox list": errors.New("run openshell sandbox list: exit status 1: No active gateway. Set one with: openshell gateway select <name>"),
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if len(snap.Sandboxes) != 0 {
		t.Fatalf("Sandboxes = %#v, want empty when no gateway is selected", snap.Sandboxes)
	}
	if snap.Router == "" {
		t.Fatal("Router was empty; refresh should continue after the empty sandbox list")
	}
}

func TestCLIBackendRefreshTreatsStoppedGatewayAsEmptySandboxList(t *testing.T) {
	connectionErr := errors.New("run openshell sandbox list: exit status 1: Error: transport error: tcp connect error: Connection refused (os error 61)")
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":true,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[]}`),
			"version":                            []byte("noca 0.3.7\n"),
		},
		errors: map[string]error{
			"gateway status":             connectionErr,
			"--output json sandbox list": connectionErr,
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if len(snap.Sandboxes) != 0 {
		t.Fatalf("Sandboxes = %#v, want empty when gateway is stopped", snap.Sandboxes)
	}
	if snap.Gateway != "stopped" {
		t.Fatalf("Gateway = %q, want stopped", snap.Gateway)
	}
}

func TestCLIBackendRefreshTreatsTLSHandshakeAsStartingGateway(t *testing.T) {
	startingErr := errors.New("run openshell sandbox list: exit status 1: Error: transport error: tls handshake eof")
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":true,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[]}`),
			"version":                            []byte("noca 0.3.7\n"),
		},
		errors: map[string]error{
			"gateway status":             startingErr,
			"--output json sandbox list": startingErr,
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if len(snap.Sandboxes) != 0 {
		t.Fatalf("Sandboxes = %#v, want empty while gateway is starting", snap.Sandboxes)
	}
	if snap.Gateway != "starting" {
		t.Fatalf("Gateway = %q, want starting", snap.Gateway)
	}
}

func TestCLIBackendRefreshUsesGatewayStatusForHeader(t *testing.T) {
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json sandbox list":         []byte(`{"sandboxes":[],"bindings":[]}`),
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":false,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[]}`),
			"gateway status":                     []byte("Gateway: openshell\nServer: https://example.test\nStatus: Connected\nVersion: 0.0.106\n"),
			"version":                            []byte("noca 0.3.7\n"),
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if snap.Router != "stopped" {
		t.Fatalf("Router = %q, want stopped router status", snap.Router)
	}
	if snap.Gateway != "connected" {
		t.Fatalf("Gateway = %q, want connected", snap.Gateway)
	}
}

func TestParseGatewayStatusHandlesANSIOutput(t *testing.T) {
	raw := []byte("\x1b[1m\x1b[36mServer Status\x1b[39m\x1b[0m\n\n  \x1b[2mGateway:\x1b[0m openshell\n  \x1b[2mServer:\x1b[0m https://127.0.0.1:8080\n  \x1b[2mStatus:\x1b[0m \x1b[32mConnected\x1b[39m\n  \x1b[2mVersion:\x1b[0m 0.0.106\n")

	if got := parseGatewayStatus(raw); got != "connected" {
		t.Fatalf("parseGatewayStatus() = %q, want connected", got)
	}
}

func TestCLIBackendRefreshDecodesSandboxDetailFields(t *testing.T) {
	stateEntered := time.Date(2026, 5, 20, 9, 30, 0, 0, time.UTC)
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json sandbox list": []byte(`{"sandboxes":[{
				"id":"sbx-detail",
				"name":"detail-box",
				"state":"failed",
				"interface":"lite",
				"image":"custom-image",
				"region":"local-dev",
				"gateway":"openshell-test",
				"sandbox_package":"package-image",
				"openshell_version":"v0.0.106",
				"agent_version":"agent-v2",
				"last_error":"refresh failed",
				"vcpus":12,
				"ram_gib":24,
				"disk_gib":160,
				"bridge_port":9876,
				"state_entered":"2026-05-20T09:30:00Z",
				"created_at":"2026-05-20T09:00:00Z",
				"updated_at":"2026-05-20T09:10:00Z",
				"last_refresh_at":"2026-05-20T09:20:00Z"
			}],"bindings":[]}`),
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":true,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[]}`),
			"version":                            []byte("noca 0.3.7\n"),
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if len(snap.Sandboxes) != 1 {
		t.Fatalf("Sandboxes = %#v", snap.Sandboxes)
	}
	sb := snap.Sandboxes[0]
	if sb.Name != "detail-box" || sb.Image != "custom-image" || sb.Region != "local-dev" || sb.Gateway != "openshell-test" || sb.AgentVersion != "agent-v2" || sb.LastError != "refresh failed" {
		t.Fatalf("sandbox detail strings = %#v", sb)
	}
	if sb.Interface != "lite" {
		t.Fatalf("sandbox Interface = %q, want lite", sb.Interface)
	}
	if sb.VCPUs != 12 || sb.RAMGi != 24 || sb.DiskGi != 160 || sb.BridgePort != 9876 {
		t.Fatalf("sandbox resource details = %#v", sb)
	}
	if !sb.StateEntered.Equal(stateEntered) {
		t.Fatalf("StateEntered = %v, want %v", sb.StateEntered, stateEntered)
	}
}

func TestTaskRunRequestOnlyCarriesEffectiveFields(t *testing.T) {
	requestType := reflect.TypeOf(TaskRunRequest{})
	for _, field := range []string{
		"PlanningRoute",
		"GeneralRoute",
		"CUARoute",
		"RequireTerminal",
		"RequireBrowser",
		"RequireCUA",
		"TimeoutSeconds",
		"Model",
	} {
		if _, ok := requestType.FieldByName(field); ok {
			t.Fatalf("TaskRunRequest has ignored field %s", field)
		}
	}
}

func TestRuntimeCLIProvisionSandboxFailureMarksPendingRow(t *testing.T) {
	backend := &fakeRuntimeBackend{
		operationFn: func(context.Context, Operation, ProgressFunc) (OperationResult, error) {
			return OperationResult{}, errors.New("Docker stream error: 401 Unauthorized")
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	pendingID := runtime.ProvisionSandbox("demo-sandbox", "local", "ubuntu:24.04")

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		for _, sb := range s.Sandboxes {
			if sb.ID == pendingID && sb.State == SandboxFailed && strings.Contains(sb.LastError, "401 Unauthorized") {
				return true
			}
		}
		return false
	})
}

func TestRuntimeCLIRefreshDropsOrphanedPendingVM(t *testing.T) {
	runtime := NewRuntime(RuntimeOptions{backend: &fakeRuntimeBackend{}})
	runtime.snap.BYOVMs = []BYOVM{{
		ID:           "vm-pending-dead",
		Name:         "vm-pending-dead",
		Host:         "creating",
		Agent:        AgentInstalling,
		StateEntered: time.Now().Add(-time.Hour),
	}}

	runtime.applyLifecycleSnapshot(LifecycleSnapshot{BYOVMs: []BYOVM{{
		ID:           "vm-live",
		Name:         "vm-live",
		Host:         "192.168.2.9",
		Port:         22,
		User:         "ubuntu",
		SSH:          SSHUp,
		Agent:        AgentInstalled,
		StateEntered: time.Now(),
	}}})

	if len(runtime.snap.BYOVMs) != 1 || runtime.snap.BYOVMs[0].ID != "vm-live" {
		t.Fatalf("BYOVMs = %#v, want only live VM", runtime.snap.BYOVMs)
	}
}

func TestRuntimeCLIRefreshKeepsFailedPendingVM(t *testing.T) {
	runtime := NewRuntime(RuntimeOptions{backend: &fakeRuntimeBackend{}})
	runtime.snap.BYOVMs = []BYOVM{{
		ID:           "byovm-pending-fail",
		Name:         "byovm-pending-fail",
		Host:         "pending",
		SSH:          SSHDown,
		Agent:        AgentFailed,
		LastError:    "service launch failed",
		StateEntered: time.Now().Add(-time.Hour),
	}}

	runtime.applyLifecycleSnapshot(LifecycleSnapshot{BYOVMs: []BYOVM{{
		ID:           "vm-live",
		Name:         "vm-live",
		Host:         "192.168.2.9",
		Port:         22,
		User:         "ubuntu",
		SSH:          SSHUp,
		Agent:        AgentInstalled,
		StateEntered: time.Now(),
	}}})

	if len(runtime.snap.BYOVMs) != 2 {
		t.Fatalf("BYOVMs = %#v, want live VM plus failed pending VM", runtime.snap.BYOVMs)
	}
	if runtime.snap.BYOVMs[1].ID != "byovm-pending-fail" || runtime.snap.BYOVMs[1].Agent != AgentFailed {
		t.Fatalf("failed pending VM was not preserved: %#v", runtime.snap.BYOVMs)
	}
}

func TestEmptyRuntimeDoesNotSeedRecords(t *testing.T) {
	runtime := NewEmptyRuntime()
	snap := runtime.Snapshot()
	if len(snap.Sandboxes) != 0 || len(snap.BYOVMs) != 0 || len(snap.Tasks) != 0 ||
		len(snap.Providers) != 0 || len(snap.Routes) != 0 || len(snap.Logs) != 0 ||
		len(snap.Credentials) != 0 || len(snap.Config) != 0 {
		t.Fatalf("empty runtime contains data: %#v", snap)
	}
}

func TestRuntimeSnapshotReturnsImmutableCopy(t *testing.T) {
	runtime := NewEmptyRuntime()
	runtime.snap.Sandboxes = []Sandbox{{
		ID:       "sbx-live",
		BoundVMs: []Binding{{SandboxID: "sbx-live", VMID: "vm-live", Role: RoleTerminal}},
	}}
	runtime.snap.BYOVMs = []BYOVM{{
		ID:             "vm-live",
		Caps:           []string{"terminal_use"},
		BoundSandboxes: []Binding{{SandboxID: "sbx-live", VMID: "vm-live", Role: RoleTerminal}},
	}}
	runtime.snap.Providers = []Provider{{Name: "nvidia", Models: []string{"model-a"}}}
	runtime.snap.RouteMetrics = map[string][]InferenceMetric{
		"noca/cua": {{ReqS: 1}},
	}
	runtime.snap.Logs = []LogLine{{
		Msg:    "hello",
		Fields: map[string]string{"sbx": "sbx-live"},
	}}
	runtime.snap.Config = []ConfigNode{{
		Key:      "root",
		Children: []ConfigNode{{Key: "child", Value: "value"}},
	}}

	snap := runtime.Snapshot()
	snap.Sandboxes[0].BoundVMs[0].VMID = "changed"
	snap.BYOVMs[0].Caps[0] = "changed"
	snap.BYOVMs[0].BoundSandboxes[0].VMID = "changed"
	snap.Providers[0].Models[0] = "changed"
	snap.RouteMetrics["noca/cua"][0].ReqS = 99
	snap.Logs[0].Fields["sbx"] = "changed"
	snap.Config[0].Children[0].Value = "changed"

	next := runtime.Snapshot()
	if next.Sandboxes[0].BoundVMs[0].VMID != "vm-live" ||
		next.BYOVMs[0].Caps[0] != "terminal_use" ||
		next.BYOVMs[0].BoundSandboxes[0].VMID != "vm-live" ||
		next.Providers[0].Models[0] != "model-a" ||
		next.RouteMetrics["noca/cua"][0].ReqS != 1 ||
		next.Logs[0].Fields["sbx"] != "sbx-live" ||
		next.Config[0].Children[0].Value != "value" {
		t.Fatalf("snapshot mutation leaked into runtime: %#v", next)
	}
}

func TestEmptyRuntimeDoesNotCreateRecordsWithoutBackend(t *testing.T) {
	runtime := NewEmptyRuntime()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	if id := runtime.ProvisionSandbox("demo", "local", "image"); id != "" {
		t.Fatalf("ProvisionSandbox() = %q, want empty id without backend", id)
	}
	if id := runtime.CreateVM(VMCreateRequest{Name: "vm-demo"}); id != "" {
		t.Fatalf("CreateVM() = %q, want empty id without backend", id)
	}
	if id := runtime.StartTask(TaskRunRequest{SandboxID: "sbx-demo", Prompt: "do work"}); id != "" {
		t.Fatalf("StartTask() = %q, want empty id without backend", id)
	}

	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return logContains(s.Logs, "live backend is not configured")
	})
	snap := runtime.Snapshot()
	if len(snap.Sandboxes) != 0 || len(snap.BYOVMs) != 0 || len(snap.Tasks) != 0 {
		t.Fatalf("empty runtime created records: %#v", snap)
	}
}

func waitForSnapshot(t *testing.T, runtime *Runtime, ok func(Snapshot) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok(runtime.Snapshot()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition was not met; snapshot: %#v", runtime.Snapshot())
}

func logContains(logs []LogLine, needle string) bool {
	for _, line := range logs {
		if strings.Contains(line.Msg, needle) {
			return true
		}
	}
	return false
}

func logContainsForSandbox(logs []LogLine, needle, sandboxID string) bool {
	for _, line := range logs {
		if strings.Contains(line.Msg, needle) && line.Fields["sbx"] == sandboxID {
			return true
		}
	}
	return false
}

func waitForLogContains(t *testing.T, runtime *Runtime, needle string) {
	t.Helper()
	waitForSnapshot(t, runtime, func(s Snapshot) bool {
		return logContains(s.Logs, needle)
	})
}

func snapshotHasTarget(s Snapshot, id string) bool {
	for _, target := range s.BYOVMs {
		if target.ID == id {
			return true
		}
	}
	return false
}

func snapshotHasBinding(s Snapshot, sandboxID, vmID string, role BindingRole) bool {
	for _, binding := range s.Bindings {
		if binding.SandboxID == sandboxID && binding.VMID == vmID && binding.Role == role {
			return true
		}
	}
	return false
}

type fakeRuntimeBackend struct {
	refreshFn   func(context.Context) (LifecycleSnapshot, error)
	operationFn func(context.Context, Operation, ProgressFunc) (OperationResult, error)
}

func (f *fakeRuntimeBackend) Refresh(ctx context.Context) (LifecycleSnapshot, error) {
	if f.refreshFn != nil {
		return f.refreshFn(ctx)
	}
	return LifecycleSnapshot{}, nil
}

func (f *fakeRuntimeBackend) RunOperation(ctx context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
	if f.operationFn != nil {
		return f.operationFn(ctx, op, progress)
	}
	return OperationResult{}, errors.New("unexpected RunOperation")
}

type staticCommandRunner struct {
	output []byte
	err    error
}

func (s staticCommandRunner) Run(context.Context, ProgressFunc, ...string) ([]byte, error) {
	return s.output, s.err
}

type stdinCommandRecorder struct {
	stdin string
	args  []string
}

func (s *stdinCommandRecorder) Run(context.Context, ProgressFunc, ...string) ([]byte, error) {
	return nil, errors.New("Run called; want RunWithStdin")
}

func (s *stdinCommandRecorder) RunWithStdin(_ context.Context, _ ProgressFunc, stdin string, args ...string) ([]byte, error) {
	s.stdin = stdin
	s.args = append([]string{}, args...)
	return []byte(`{"ok":true}`), nil
}

type mappedCommandRunner struct {
	responses map[string][]byte
	errors    map[string]error
}

func (m mappedCommandRunner) Run(_ context.Context, _ ProgressFunc, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	if err, ok := m.errors[key]; ok {
		return nil, err
	}
	if out, ok := m.responses[key]; ok {
		return out, nil
	}
	return nil, errors.New("unexpected command: " + key)
}

func TestRouterSnapshotParsesRouteCapability(t *testing.T) {
	runner := mappedCommandRunner{
		responses: map[string][]byte{
			"--output json sandbox list":         []byte(`{"sandboxes":[],"bindings":[]}`),
			"--output json vm list":              []byte(`{"vms":[]}`),
			"--output json router status":        []byte(`{"healthy":true,"listen":":8090","metrics":[],"provider_stats":{},"route_metrics":{},"recent":[]}`),
			"--output json router provider list": []byte(`{"providers":[]}`),
			"--output json router route list":    []byte(`{"routes":[{"alias":"noca/parser","provider":"nvcf-parser","model":"omni-parser","capability":"parser","timeout":30}]}`),
			"version":                            []byte("noca 0.3.7\n"),
		},
	}
	backend := &CLIBackend{Commands: runner}

	snap, err := backend.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if len(snap.Routes) != 1 {
		t.Fatalf("Routes = %#v, want exactly one route", snap.Routes)
	}
	if got := snap.Routes[0].Capability; got != "parser" {
		t.Fatalf("Capability = %q, want parser", got)
	}
}

func TestRouterRouteAddOperationIncludesCapability(t *testing.T) {
	op := routerRouteAddOperation("noca/parser", ProviderKind("nvcf-parser"), "omni-parser", "parser", 30)
	joined := strings.Join(op.Args, " ")
	if !strings.Contains(joined, "--capability parser") {
		t.Fatalf("args missing --capability parser: %v", op.Args)
	}
}

func TestRouterRouteAddOperationOmitsEmptyCapability(t *testing.T) {
	op := routerRouteAddOperation("noca/general", ProviderKind("nvidia"), "m", "", 60)
	for _, a := range op.Args {
		if a == "--capability" {
			t.Fatalf("did not expect --capability flag with empty capability: %v", op.Args)
		}
	}
}

func TestSetupRouteWithNewProviderCreatesProviderThenRoute(t *testing.T) {
	var mu sync.Mutex
	var recorded [][]string
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			mu.Lock()
			recorded = append(recorded, append([]string{}, op.Args...))
			mu.Unlock()
			return OperationResult{}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.SetupRoute(&NewProvider{Name: "nvidia-prod", Type: "nvidia", APIKeyEnv: "NVIDIA_API_KEY"},
		"noca/general", ProviderKind("nvidia-prod"), "aws/anthropic/bedrock-claude-opus-4-6", "chat", 60)

	got := waitForRecordedCommands(t, &mu, &recorded, 2)
	if !commandHasSequence(got[0], "router", "provider", "create") {
		t.Fatalf("recorded[0] = %v, want router provider create", got[0])
	}
	if !commandHasSequence(got[1], "router", "route", "add") {
		t.Fatalf("recorded[1] = %v, want router route add", got[1])
	}
}

func TestSetupRouteWithoutProviderOnlyAddsRoute(t *testing.T) {
	var mu sync.Mutex
	var recorded [][]string
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			mu.Lock()
			recorded = append(recorded, append([]string{}, op.Args...))
			mu.Unlock()
			return OperationResult{}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.SetupRoute(nil, "noca/general", ProviderKind("nvidia-prod"), "model-x", "chat", 60)

	got := waitForRecordedCommands(t, &mu, &recorded, 1)
	if !commandHasSequence(got[0], "router", "route", "add") {
		t.Fatalf("recorded[0] = %v, want router route add", got[0])
	}
	// Give a provider-create the chance to (erroneously) appear before asserting count.
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(recorded) != 1 {
		t.Fatalf("recorded = %v, want exactly one command (route add only)", recorded)
	}
}

func TestSetupRouteSkipsRouteWhenProviderCreateFails(t *testing.T) {
	var mu sync.Mutex
	var recorded [][]string
	backend := &fakeRuntimeBackend{
		operationFn: func(_ context.Context, op Operation, _ ProgressFunc) (OperationResult, error) {
			mu.Lock()
			recorded = append(recorded, append([]string{}, op.Args...))
			mu.Unlock()
			if commandHasSequence(op.Args, "router", "provider", "create") {
				return OperationResult{}, errors.New("provider create boom")
			}
			return OperationResult{}, nil
		},
	}
	runtime := NewRuntime(RuntimeOptions{backend: backend})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runtime.Run(ctx)

	runtime.SetupRoute(&NewProvider{Name: "nvidia-prod", Type: "nvidia", APIKeyEnv: "NVIDIA_API_KEY"},
		"noca/general", ProviderKind("nvidia-prod"), "model-x", "chat", 60)

	got := waitForRecordedCommands(t, &mu, &recorded, 1)
	if !commandHasSequence(got[0], "router", "provider", "create") {
		t.Fatalf("recorded[0] = %v, want router provider create", got[0])
	}
	// Give a route-add the chance to (erroneously) appear before asserting.
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	for _, cmd := range recorded {
		if commandHasSequence(cmd, "router", "route", "add") {
			mu.Unlock()
			t.Fatalf("route add must not run after provider create failure: %v", recorded)
		}
	}
	if len(recorded) != 1 {
		mu.Unlock()
		t.Fatalf("recorded = %v, want exactly one command (provider create only)", recorded)
	}
	mu.Unlock()

	if routes := runtime.Snapshot().Routes; len(routes) != 0 {
		t.Fatalf("snapshot routes = %v, want none (optimistic route must not be added)", routes)
	}
}

func waitForRecordedCommands(t *testing.T, mu *sync.Mutex, recorded *[][]string, n int) [][]string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(*recorded) >= n {
			got := append([][]string{}, (*recorded)...)
			mu.Unlock()
			return got
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := append([][]string{}, (*recorded)...)
	mu.Unlock()
	t.Fatalf("timed out waiting for %d commands; got %v", n, got)
	return nil
}

func commandHasSequence(args []string, parts ...string) bool {
	return strings.Contains(strings.Join(args, " "), strings.Join(parts, " "))
}

func TestRouterRouteUpdateOperationIncludesCapability(t *testing.T) {
	op := routerRouteUpdateOperation("noca/old", "noca/general", ProviderKind("nvidia"), "m", "chat", 60)
	joined := strings.Join(op.Args, " ")
	if !strings.Contains(joined, "--capability chat") {
		t.Fatalf("update args missing --capability chat: %v", op.Args)
	}
	// oldAlias must be a positional arg (no --flag), before the named flags.
	if !strings.Contains(joined, "route update noca/old --alias noca/general") {
		t.Fatalf("update args have wrong positional/ordering: %v", op.Args)
	}
}
