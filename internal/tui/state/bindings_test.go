// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDeriveBindingsKeepsLiveActiveBindingActive(t *testing.T) {
	now := time.Now().UTC()
	runtime := NewEmptyRuntime()
	runtime.snap.Now = now
	runtime.snap.Sandboxes = []Sandbox{{ID: "sbx-live", State: SandboxReady}}
	runtime.snap.BYOVMs = []BYOVM{{
		ID: "vm-live", SSH: SSHUp, Agent: AgentInstalled,
		Caps: []string{"terminal_use"},
	}}
	runtime.snap.Bindings = []Binding{{
		SandboxID: "sbx-live",
		VMID:      "vm-live",
		Role:      RoleTerminal,
		Since:     now,
		Status:    BindingActive,
	}}

	runtime.deriveBindings()

	if got := runtime.snap.Bindings[0].Status; got != BindingActive {
		t.Fatalf("binding status = %s, want %s", got, BindingActive)
	}
	if got := runtime.snap.Sandboxes[0].BoundVMs[0].Status; got != BindingActive {
		t.Fatalf("sandbox binding status = %s, want %s", got, BindingActive)
	}
}

func TestLinkWhenReadyDefersPendingSandboxLink(t *testing.T) {
	ops := make(chan Operation, 1)
	runtime := newRuntime(emptySnapshot(time.Now().UTC()), &fakeRuntimeBackend{
		operationFn: func(ctx context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
			ops <- op
			return OperationResult{}, nil
		},
	}, time.Now().UTC())
	runtime.snap.BYOVMs = []BYOVM{{ID: "vm-live", SSH: SSHUp, Agent: AgentInstalled, Caps: []string{"terminal_use"}}}

	runtime.LinkWhenReady("sbx-pending-1", "vm-live", RoleTerminal)
	runOneRuntimeAction(t, runtime)

	if len(runtime.pendingLinks) != 1 {
		t.Fatalf("pendingLinks = %#v, want one deferred link", runtime.pendingLinks)
	}
	select {
	case op := <-ops:
		t.Fatalf("operation ran before sandbox was ready: %#v", op.Args)
	default:
	}

	runtime.mu.Lock()
	runtime.resolvePendingSandboxLinkLocked("sbx-pending-1", "sbx-live")
	runtime.mu.Unlock()

	select {
	case op := <-ops:
		if got := strings.Join(op.Args, " "); got != "sandbox link sbx-live vm-live" {
			t.Fatalf("operation args = %q, want sandbox link sbx-live vm-live", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for deferred link operation")
	}
}

func runOneRuntimeAction(t *testing.T, runtime *Runtime) {
	t.Helper()
	select {
	case action := <-runtime.actions:
		runtime.mu.Lock()
		action()
		runtime.mu.Unlock()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for runtime action")
	}
}
