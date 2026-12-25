// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

func TestProvisionFormOnlyExposesSandboxCreateFlags(t *testing.T) {
	values := NewProvisionForm().Values()
	for _, key := range []string{"name"} {
		if _, ok := values[key]; !ok {
			t.Fatalf("provision form missing CLI-backed field %q; values=%#v", key, values)
		}
	}
	for _, key := range []string{"byovm", "lite", "segment", "image", "region", "vcpu", "ram", "disk"} {
		if _, ok := values[key]; ok {
			t.Fatalf("provision form exposes unsupported CLI field %q; values=%#v", key, values)
		}
	}
}

func TestProvisionRequestOnlyUsesSupportedCreateFields(t *testing.T) {
	req := provisionRequestFromValues(map[string]string{
		"name":  "sbx-live",
		"byovm": "user@host",
		"lite":  "on",
	})

	if req.Name != "sbx-live" {
		t.Fatalf("Name = %q, want sbx-live", req.Name)
	}
	if req.BYOVM != "" || req.Lite {
		t.Fatalf("unsupported create fields should be ignored, got %#v", req)
	}
}

func TestEditFormOnlyExposesSandboxEditFlags(t *testing.T) {
	values := NewEditForm(state.Sandbox{ID: "sbx-live", Name: "sbx-live"}).Values()
	for _, key := range []string{"parser"} {
		if _, ok := values[key]; !ok {
			t.Fatalf("edit form missing CLI-backed field %q; values=%#v", key, values)
		}
	}
	for _, key := range []string{"lite", "segment", "name", "image", "region", "vcpu", "ram", "disk"} {
		if _, ok := values[key]; ok {
			t.Fatalf("edit form exposes unsupported CLI field %q; values=%#v", key, values)
		}
	}
}

func TestSandboxDetailUsesClearBridgeAndGatewayLabels(t *testing.T) {
	screen := newSandboxesScreen(&fakeSandboxesRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Sandboxes: []state.Sandbox{{
			ID: "sbx-live", Name: "sbx-live", State: state.SandboxReady,
			Interface: "lite", Image: "managed", Region: "local", BridgePort: 8765, Gateway: "openshell",
		}},
	})

	view := stripANSI(screen.renderDetail(120, 8, false))
	if !strings.Contains(view, "bridge port: tcp/8765") {
		t.Fatalf("sandbox detail should include clear bridge port copy:\n%s", view)
	}
	if !strings.Contains(view, "gateway: openshell") {
		t.Fatalf("sandbox detail should include clear gateway copy:\n%s", view)
	}
	if !strings.Contains(view, "interface: lite") {
		t.Fatalf("sandbox detail should include the lite interface:\n%s", view)
	}
}

func TestSandboxListShowsRegularAndLiteInterfaces(t *testing.T) {
	screen := newSandboxesScreen(&fakeSandboxesRuntime{})
	screen.SetSnapshot(state.Snapshot{Sandboxes: []state.Sandbox{
		{ID: "sbx-regular", Name: "regular-box", Interface: "regular", State: state.SandboxReady},
		{ID: "sbx-lite", Name: "lite-box", Interface: "lite", State: state.SandboxReady},
	}})

	view := strings.ToLower(stripANSI(screen.renderLeft(62, 10)))
	for _, want := range []string{"interface", "regular", "lite"} {
		if !strings.Contains(view, want) {
			t.Fatalf("sandbox list missing %q:\n%s", want, view)
		}
	}
}

var (
	tabKey   = tea.KeyMsg{Type: tea.KeyTab}
	enterKey = tea.KeyMsg{Type: tea.KeyEnter}
	escKey   = tea.KeyMsg{Type: tea.KeyEsc}
)

func sandboxEditorFixture() (sandboxesScreen, *fakeSandboxesRuntime) {
	runtime := &fakeSandboxesRuntime{}
	screen := newSandboxesScreen(runtime)
	screen.SetSnapshot(state.Snapshot{
		Sandboxes: []state.Sandbox{{
			ID: "sbx-live", Name: "sbx-live", State: state.SandboxReady,
		}},
		BYOVMs: []state.BYOVM{
			{
				ID:    "vm-a",
				Name:  "vm-a",
				Host:  "10.0.0.1",
				SSH:   state.SSHUp,
				Agent: state.AgentInstalled,
				Caps:  []string{"terminal_use", "browser_use", "computer_use"},
			},
			{
				ID:    "vm-b",
				Name:  "vm-b",
				Host:  "10.0.0.2",
				SSH:   state.SSHUp,
				Agent: state.AgentInstalled,
				Caps:  []string{"terminal_use", "browser_use", "computer_use"},
			},
		},
	})
	return screen, runtime
}

func TestBindingEditorEnterLinksHighlightedVM(t *testing.T) {
	screen, runtime := sandboxEditorFixture()

	screen, _ = screen.Update(tabKey)
	if !screen.editor.InEditor() {
		t.Fatalf("Tab should focus the editor, got area=%d", screen.editor.area)
	}
	screen, _ = screen.Update(enterKey)

	if len(runtime.binds) != 1 {
		t.Fatalf("Bind calls = %d, want 1: %#v", len(runtime.binds), runtime.binds)
	}
	if got := runtime.binds[0]; got.sandboxID != "sbx-live" || got.vmID != "vm-a" {
		t.Fatalf("Bind args = %+v, want sandboxID=sbx-live vmID=vm-a", got)
	}
	if len(runtime.unbinds) != 0 {
		t.Fatalf("Unbind calls = %d, want 0: %#v", len(runtime.unbinds), runtime.unbinds)
	}
}

func TestBindingEditorEnterOnBoundVMUnlinks(t *testing.T) {
	screen, runtime := sandboxEditorFixture()
	snap := screen.snap
	snap.Bindings = []state.Binding{{
		SandboxID: "sbx-live", VMID: "vm-a", Role: state.RoleTerminal,
	}}
	screen.SetSnapshot(snap)

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(enterKey)

	if len(runtime.binds) != 0 {
		t.Fatalf("Bind calls = %d, want 0 (already linked): %#v", len(runtime.binds), runtime.binds)
	}
	if len(runtime.unbinds) != 1 || runtime.unbinds[0].vmID != "vm-a" {
		t.Fatalf("expected single Unbind for vm-a, got %#v", runtime.unbinds)
	}
}

func TestBindingEditorReplaceIsTwoStep(t *testing.T) {
	screen, runtime := sandboxEditorFixture()
	snap := screen.snap
	snap.Bindings = []state.Binding{{
		SandboxID: "sbx-live", VMID: "vm-a", Role: state.RoleTerminal,
	}}
	screen.SetSnapshot(snap)

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(keyMsg("j"))
	screen, _ = screen.Update(enterKey)

	if len(runtime.binds) != 0 {
		t.Fatalf("first Enter should stage replace, not Bind; got %#v", runtime.binds)
	}
	if !screen.editor.pending.active || screen.editor.pending.from != "vm-a" || screen.editor.pending.to != "vm-b" {
		t.Fatalf("pending replace not staged: %+v", screen.editor.pending)
	}

	screen, _ = screen.Update(enterKey)
	if len(runtime.binds) != 1 || runtime.binds[0].vmID != "vm-b" {
		t.Fatalf("second Enter should confirm replace to vm-b, got %#v", runtime.binds)
	}
	if screen.editor.pending.active {
		t.Fatalf("pending replace should clear after confirm: %+v", screen.editor.pending)
	}
}

func TestBindingEditorRForceReplacesImmediately(t *testing.T) {
	screen, runtime := sandboxEditorFixture()
	snap := screen.snap
	snap.Bindings = []state.Binding{{
		SandboxID: "sbx-live", VMID: "vm-a", Role: state.RoleTerminal,
	}}
	screen.SetSnapshot(snap)

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(keyMsg("j"))
	screen, _ = screen.Update(keyMsg("r"))

	if len(runtime.binds) != 1 || runtime.binds[0].vmID != "vm-b" {
		t.Fatalf("r should force-replace to vm-b, got %#v", runtime.binds)
	}
	if screen.editor.pending.active {
		t.Fatalf("pending should clear on force replace: %+v", screen.editor.pending)
	}
}

func TestBindingEditorUUnlinksBoundVM(t *testing.T) {
	screen, runtime := sandboxEditorFixture()
	snap := screen.snap
	snap.Bindings = []state.Binding{{
		SandboxID: "sbx-live", VMID: "vm-a", Role: state.RoleTerminal,
	}}
	screen.SetSnapshot(snap)

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(keyMsg("u"))

	if len(runtime.unbinds) != 1 || runtime.unbinds[0].vmID != "vm-a" {
		t.Fatalf("u should unlink vm-a, got %#v", runtime.unbinds)
	}
}

func TestBindingEditorEscCancelsPending(t *testing.T) {
	screen, runtime := sandboxEditorFixture()
	snap := screen.snap
	snap.Bindings = []state.Binding{{
		SandboxID: "sbx-live", VMID: "vm-a", Role: state.RoleTerminal,
	}}
	screen.SetSnapshot(snap)

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(keyMsg("j"))
	screen, _ = screen.Update(enterKey)
	if !screen.editor.pending.active {
		t.Fatalf("pending should be staged before Esc")
	}

	screen, _ = screen.Update(escKey)
	if screen.editor.pending.active {
		t.Fatalf("Esc should cancel pending replace: %+v", screen.editor.pending)
	}
	if !screen.editor.InEditor() {
		t.Fatalf("Esc with active pending should stay in editor; area=%d", screen.editor.area)
	}
	if len(runtime.binds) != 0 {
		t.Fatalf("Esc on pending must not Bind; got %#v", runtime.binds)
	}
}

func TestSandboxesTabBlocksBindingWhenListEmpty(t *testing.T) {
	runtime := &fakeSandboxesRuntime{}
	screen := newSandboxesScreen(runtime)
	screen.SetSnapshot(state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx-live", Name: "sbx-live", State: state.SandboxReady}},
		BYOVMs: []state.BYOVM{{
			ID: "vm-a", Name: "vm-a", Host: "10.0.0.1",
			SSH: state.SSHUp, Agent: state.AgentInstalled,
			Caps: []string{"terminal_use"},
		}},
	})

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(enterKey)
	if len(runtime.binds) != 1 {
		t.Fatalf("bind with sandbox selected: %#v", runtime.binds)
	}

	screen.SetSnapshot(state.Snapshot{
		BYOVMs: screen.snap.BYOVMs,
	})
	if screen.editor.InEditor() {
		t.Fatal("empty sandbox list should blur binding editor")
	}
	if screen.editor.selectedSbx != "" {
		t.Fatalf("selectedSbx = %q, want empty", screen.editor.selectedSbx)
	}

	screen, _ = screen.Update(tabKey)
	if screen.editor.InEditor() {
		t.Fatal("Tab must not focus editor when no sandbox is selected")
	}
	screen, _ = screen.Update(enterKey)
	if len(runtime.binds) != 1 {
		t.Fatalf("Enter with empty list must not bind; binds=%#v", runtime.binds)
	}
}

func TestBindingEditorTabFromVMsBlursToSandboxList(t *testing.T) {
	screen, _ := sandboxEditorFixture()

	screen, _ = screen.Update(tabKey)
	if !screen.editor.InEditor() {
		t.Fatalf("first Tab should focus VMs panel")
	}
	screen, _ = screen.Update(tabKey)
	if screen.editor.InEditor() {
		t.Fatalf("Tab from VMs should blur back to sandbox list (Roles is non-focusable); area=%d", screen.editor.area)
	}
}

func TestBindingEditorRejectsVMWithNoCapabilities(t *testing.T) {
	runtime := &fakeSandboxesRuntime{}
	screen := newSandboxesScreen(runtime)
	screen.SetSnapshot(state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx-live", Name: "sbx-live", State: state.SandboxReady}},
		BYOVMs: []state.BYOVM{{
			ID: "vm-bare", Name: "vm-bare", Host: "10.0.0.9",
			SSH: state.SSHUp, Agent: state.AgentInstalled,
			Caps: nil,
		}},
	})

	screen, _ = screen.Update(tabKey)
	screen, _ = screen.Update(enterKey)

	if len(runtime.binds) != 0 {
		t.Fatalf("VM with no caps must not be bound; got %#v", runtime.binds)
	}
}

func TestSandboxEditSubmitsEditOperation(t *testing.T) {
	runtime := &fakeSandboxesRuntime{}
	screen := newSandboxesScreen(runtime)
	screen.SetSnapshot(state.Snapshot{Sandboxes: []state.Sandbox{{
		ID:    "sbx-live",
		Name:  "sbx-live",
		State: state.SandboxReady,
	}}})

	var cmd tea.Cmd
	screen, cmd = screen.Update(keyMsg("e"))
	if cmd == nil {
		t.Fatal("expected edit form init command")
	}
	if !screen.hasForm || screen.formMode != sandboxFormEdit || screen.formTarget != "sbx-live" {
		t.Fatalf("edit form not opened correctly: hasForm=%v mode=%q target=%q", screen.hasForm, screen.formMode, screen.formTarget)
	}

	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if runtime.editID != "sbx-live" {
		t.Fatalf("EditSandbox id = %q, want sbx-live", runtime.editID)
	}
	if runtime.provisionCalls != 0 {
		t.Fatalf("edit submitted through provision path %d times", runtime.provisionCalls)
	}
	if screen.hasForm || screen.formMode != "" || screen.formTarget != "" {
		t.Fatalf("form state not cleared: hasForm=%v mode=%q target=%q", screen.hasForm, screen.formMode, screen.formTarget)
	}
}

type fakeSandboxesRuntime struct {
	provisionCalls int
	editID         string
	editReq        state.SandboxEditRequest
	binds          []bindingCall
	unbinds        []bindingCall
}

type bindingCall struct {
	sandboxID string
	vmID      string
	role      state.BindingRole
}

func (f *fakeSandboxesRuntime) ProvisionSandbox(string, string, string) string {
	f.provisionCalls++
	return "sbx-pending"
}

func (f *fakeSandboxesRuntime) ProvisionSandboxWithOptions(state.SandboxCreateRequest) string {
	f.provisionCalls++
	return "sbx-pending"
}

func (f *fakeSandboxesRuntime) EditSandbox(id string, req state.SandboxEditRequest) {
	f.editID = id
	f.editReq = req
}

func (f *fakeSandboxesRuntime) DestroySandbox(string)  {}
func (f *fakeSandboxesRuntime) FetchSandboxLog(string) {}

func (f *fakeSandboxesRuntime) Bind(sandboxID, vmID string, role state.BindingRole) {
	f.binds = append(f.binds, bindingCall{sandboxID: sandboxID, vmID: vmID, role: role})
}

func (f *fakeSandboxesRuntime) Unbind(sandboxID, vmID string, role state.BindingRole) {
	f.unbinds = append(f.unbinds, bindingCall{sandboxID: sandboxID, vmID: vmID, role: role})
}
