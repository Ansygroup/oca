// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

// TestSimpleConfigDrillDown verifies that the Config panel starts at the
// top-level of the noca command tree, descends into a group on Enter, and
// pops back out via Esc — the drill-down navigator pattern.
func TestSimpleConfigDrillDown(t *testing.T) {
	m := newSimpleDrillDownModel()
	if m.simplePathLabel() != "" {
		t.Fatalf("path should start empty, got %q", m.simplePathLabel())
	}

	top := m.simpleVisibleEntries()
	assertSimpleTopLevel(t, top)

	m = enterManage(t, m)
	managed := m.simpleVisibleEntries()
	requireSimpleLabelsPresent(t, managed, []string{"gateway", "target", "router", "task"})

	m.simpleRow = simpleEntryIndex(t, managed, "target")
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)

	if m.simplePathLabel() != "manage target" {
		t.Fatalf("after Enter on target, path = %q want %q", m.simplePathLabel(), "manage target")
	}
	sub := m.simpleVisibleEntries()
	if len(sub) == 0 || !sub[0].IsBack {
		t.Fatalf("subgroup should start with .. row; got %s", formatEntries(sub))
	}
	assertSimpleLabelsPresent(t, sub, "target subgroup", []string{"create", "destroy", "edit"})

	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = model.(Model)
	if m.simplePathLabel() != "manage" {
		t.Fatalf("after Esc, path should pop to manage; got %q", m.simplePathLabel())
	}
}

func newSimpleDrillDownModel() Model {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	return model.(Model)
}

func assertSimpleTopLevel(t *testing.T, entries []simpleListEntry) {
	t.Helper()
	if len(entries) == 0 {
		t.Fatal("top-level entries should not be empty")
	}
	for _, entry := range entries {
		if entry.IsBack {
			t.Fatalf("top level should not have a back row: %+v", entry)
		}
	}
	assertSimpleLabelsAbsent(t, entries, []string{"gateway", "target", "router", "task", "actions", "help", "version", "completion", "sandbox", "vm"})
	assertSimpleLabelsPresent(t, entries, "top-level", []string{"setup wizard", "manage"})
}

func assertSimpleLabelsAbsent(t *testing.T, entries []simpleListEntry, labels []string) {
	t.Helper()
	for _, label := range labels {
		for _, entry := range entries {
			if entry.Label == label {
				t.Errorf("top-level should not contain %q (now under manage); got %s", label, formatEntries(entries))
			}
		}
	}
}

func assertSimpleLabelsPresent(t *testing.T, entries []simpleListEntry, scope string, labels []string) {
	t.Helper()
	for _, label := range labels {
		found := false
		for _, entry := range entries {
			if entry.Label == label {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s missing %q; got %s", scope, label, formatEntries(entries))
		}
	}
}

func requireSimpleLabelsPresent(t *testing.T, entries []simpleListEntry, labels []string) {
	t.Helper()
	for _, label := range labels {
		simpleEntryIndex(t, entries, label)
	}
}

func TestSimpleGatewayGroupRestoresSetupCommands(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(state.Snapshot{Router: "running :8090"}))

	m := model.(Model)
	m = enterManage(t, m)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "gateway")
	view := stripANSI(m.View())
	for _, want := range []string{"Config", "gateway"} {
		if !strings.Contains(view, want) {
			t.Fatalf("simple gateway row missing %q:\n%s", want, limitLines(view, 60))
		}
	}
	for _, banned := range []string{"status: running(8090)", "gateway start", "gateway select"} {
		if strings.Contains(view, banned) {
			t.Fatalf("simple reserved pane should not render gateway detail %q:\n%s", banned, limitLines(view, 60))
		}
	}

	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)
	if m.simplePathLabel() != "manage gateway" {
		t.Fatalf("after Enter on gateway, path = %q want manage gateway", m.simplePathLabel())
	}
	for _, label := range []string{"start", "status", "stop", "destroy", "info", "select"} {
		if simpleEntryIndex(t, m.simpleVisibleEntries(), label) < 0 {
			t.Fatalf("gateway subgroup missing %q", label)
		}
	}
}

func TestSimpleProviderActionsStayUnderRouter(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(state.Snapshot{
		AuthStatus: "missing key",
		Providers:  []state.Provider{{Name: "openai-prod", Status: "missing"}},
	}))

	m := model.(Model)
	for _, entry := range m.simpleVisibleEntries() {
		if entry.Label == "provider" {
			t.Fatalf("provider should stay under router, not top-level: %s", formatEntries(m.simpleVisibleEntries()))
		}
	}
	m = enterManage(t, m)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "router")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "manage")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "provider")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)

	if m.simplePathLabel() != "manage router manage provider" {
		t.Fatalf("after Enter on manage/router/manage/provider, path = %q want manage router manage provider", m.simplePathLabel())
	}
	for _, label := range []string{"create", "list", "update", "delete", "test"} {
		if simpleEntryIndex(t, m.simpleVisibleEntries(), label) < 0 {
			t.Fatalf("provider subgroup missing %q", label)
		}
	}
}

func TestSimpleRightPaneStaysReserved(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	m := model.(Model)
	for i, entry := range m.simpleVisibleEntries() {
		if entry.Label == "target" {
			m.simpleRow = i
			break
		}
	}
	view := stripANSI(m.View())
	for _, banned := range []string{"active target:", "no linked targets", "Selected", "Enter opens subcommands", "noca gateway"} {
		if strings.Contains(view, banned) {
			t.Fatalf("simple right pane found stale copy %q:\n%s", banned, limitLines(view, 60))
		}
	}
}

func TestSimpleSubcommandEnterOpensModalForm(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	m := model.(Model)
	m = enterManage(t, m)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "task")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "start")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)

	if m.commandID != "cli.task.start" {
		t.Fatalf("commandID = %q, want cli.task.start", m.commandID)
	}
	view := stripANSI(m.View())
	for _, want := range []string{"Task Start", "Query"} {
		if !strings.Contains(view, want) {
			t.Fatalf("simple subcommand should open command form modal with %q:\n%s", want, limitLines(view, 60))
		}
	}
	if strings.Contains(view, "Selected · Task start") {
		t.Fatalf("simple command form should render as modal, not inline right pane:\n%s", limitLines(view, 60))
	}
}

func TestSimpleTargetCreateCommandKeepsSimpleMode(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	m := model.(Model)
	m = enterManage(t, m)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "target")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "create")
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(Model)

	if !m.simpleMode {
		t.Fatal("simple target create should keep simple mode while opening modal")
	}
	if m.commandID != "target.create" {
		t.Fatalf("commandID = %q, want target.create", m.commandID)
	}
	view := stripANSI(m.View())
	for _, want := range []string{"Target Create", "Sandbox", "VM", "BYOVM password"} {
		if !strings.Contains(view, want) {
			t.Fatalf("simple target create modal missing %q:\n%s", want, limitLines(view, 60))
		}
	}
}

func TestSimpleLeafCommandsDoNotSwitchToAdvancedMode(t *testing.T) {
	for _, id := range simpleAllLeafCommandIDs() {
		model, _ := New(state.NewRuntime()).dispatchCatalogCommand(id)
		m := model.(Model)
		if !m.simpleMode {
			t.Fatalf("%s switched to advanced mode", id)
		}
	}
}

func TestSimpleProgressRendersReadinessCheckpoints(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		AuthStatus: "ok",
		Router:     "running :8090",
		Gateway:    "connected",
		DefaultSbx: "sbx-live",
		Providers:  []state.Provider{{Name: "openai"}},
		Routes:     []state.Route{{Alias: "noca/planning", Model: "planning"}},
		Sandboxes:  []state.Sandbox{{ID: "sbx-live", Name: "sbx-live", State: state.SandboxReady}},
		BYOVMs:     []state.BYOVM{{ID: "vm-live", Name: "vm-live", SSH: state.SSHUp}},
		Bindings: []state.Binding{{
			SandboxID: "sbx-live",
			VMID:      "vm-live",
			Role:      state.RoleTerminal,
			Status:    state.BindingActive,
		}},
	}

	view := stripANSI(m.renderSimpleProgress(140, 4))
	for _, want := range []string{
		"● auth  ● gateway  ● router  ● target",
		"ready to run a task",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("readiness progress missing %q:\n%s", want, view)
		}
	}
	for _, field := range strings.Fields(view) {
		if field == "provider" || field == "route" {
			t.Fatalf("readiness progress should merge router config instead of rendering %q:\n%s", field, view)
		}
	}
	if strings.Contains(view, "Readiness") || strings.Contains(view, "5/5") {
		t.Fatalf("readiness progress should not render a title/count prefix:\n%s", view)
	}
}

func TestSimpleReadinessRouterRequiresServiceProviderAndRoute(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{Router: "running :8090"}

	router := simpleReadyByLabel(t, m.simpleReadiness(), "router")
	if router.ok {
		t.Fatalf("router reported ready without provider/route config (detail=%q)", router.detail)
	}

	m.snap.Providers = []state.Provider{{Name: "openai"}}
	m.snap.Routes = []state.Route{{Alias: "noca/planning"}}
	router = simpleReadyByLabel(t, m.simpleReadiness(), "router")
	if !router.ok {
		t.Fatalf("router reported not ready with service/provider/route configured (detail=%q)", router.detail)
	}
}

func TestSimpleReadinessRouterReportsMissingProviderCredentials(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		AuthStatus: "missing key",
		Router:     "running :8090",
		Providers:  []state.Provider{{Name: "openai-prod", Status: "missing"}},
	}

	router := simpleReadyByLabel(t, m.simpleReadiness(), "router")
	if router.ok {
		t.Fatalf("router reported ready=true despite missing credentials (detail=%q)", router.detail)
	}
	if !strings.Contains(router.detail, "missing key") {
		t.Fatalf("router detail = %q, want missing key guidance", router.detail)
	}
	if !strings.Contains(router.detail, "router > provider") {
		t.Fatalf("router detail = %q, want router provider path guidance", router.detail)
	}
}

func simpleReadyByLabel(t *testing.T, items []simpleReadyItem, label string) simpleReadyItem {
	t.Helper()
	for _, item := range items {
		if item.label == label {
			return item
		}
	}
	t.Fatalf("%s readiness item missing", label)
	return simpleReadyItem{}
}

func TestSimpleReadinessTargetRequiresLiveSandboxAndSSH(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		AuthStatus: "ok",
		Router:     "running :8090",
		Providers:  []state.Provider{{Name: "openai"}},
		Routes:     []state.Route{{Alias: "noca/planning"}},
		Sandboxes:  []state.Sandbox{{ID: "sbx-1", Name: "sbx-1", State: state.SandboxProvisioning}},
		BYOVMs:     []state.BYOVM{{ID: "vm-1", Name: "vm-1", SSH: state.SSHDown}},
		Bindings: []state.Binding{{
			SandboxID: "sbx-1",
			VMID:      "vm-1",
			Role:      state.RoleTerminal,
			Status:    state.BindingPending,
		}},
	}

	items := m.simpleReadiness()
	var target simpleReadyItem
	for _, item := range items {
		if item.label == "target" {
			target = item
			break
		}
	}
	if target.label == "" {
		t.Fatal("target readiness item missing")
	}
	if target.ok {
		t.Fatalf("target reported ready=true despite sandbox=Provisioning and SSH=Down (detail=%q)", target.detail)
	}
}

func TestSimpleProgressRendersTaskCheckpoints(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		Tasks: []state.Task{{
			RunID:     "run_live",
			SandboxID: "sbx-live",
			Status:    state.TaskExecuting,
			Phase:     "executing",
		}},
	}

	view := stripANSI(m.renderSimpleProgress(140, 4))
	for _, want := range []string{
		"Task 3/4",
		"● init",
		"● preflight",
		"◐ executing",
		"○ completed",
		"run_live · executing · sbx-live",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("task progress missing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"queued", "running", "planning", "terminal"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("task progress should use the init/preflight/executing/completed pipeline, found %q:\n%s", unwanted, view)
		}
	}
}

func TestSimpleProgressIgnoresTaskOnUnselectedTarget(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Sandboxes = append(snap.Sandboxes, state.Sandbox{ID: "sbx2", Name: "sbx2", State: state.SandboxReady})
	snap.BYOVMs = append(snap.BYOVMs, state.BYOVM{ID: "vm2", Name: "vm2", SSH: state.SSHUp, Agent: state.AgentInstalled})
	snap.Bindings = append(snap.Bindings, state.Binding{SandboxID: "sbx2", VMID: "vm2", Role: state.RoleTerminal, Status: state.BindingActive})
	snap.Tasks = []state.Task{{
		RunID:     "run_other",
		SandboxID: "sbx2",
		Status:    state.TaskExecuting,
		Phase:     "executing",
	}}
	m := setupModel(t, snap)
	m = m.selectTarget("sbx1", "vm1")

	view := stripANSI(m.renderSimpleProgress(140, 4))
	if strings.Contains(view, "run_other") || strings.Contains(view, "Task 3/4") {
		t.Fatalf("simple progress should not show another target's task:\n%s", view)
	}
	if !strings.Contains(view, "ready to run a task") {
		t.Fatalf("selected idle target should show readiness progress:\n%s", view)
	}
}

// TestSimplePaletteContainsLeaves verifies the command palette in simple mode
// enumerates every leaf command from the tree, regardless of current path.
func TestSimplePaletteContainsLeaves(t *testing.T) {
	runtime := state.NewRuntime()
	m := New(runtime)
	entries := m.commandPaletteEntriesForMode()
	have := map[string]bool{}
	for _, entry := range entries {
		have[entry.ID] = true
	}
	for _, id := range []string{
		"cli.gateway.start",
		"cli.gateway.select",
		"target.create",
		"target.destroy",
		"target.edit",
		"cli.router.restart",
		"cli.router.provider.create",
		"cli.task.start",
	} {
		if !have[id] {
			t.Errorf("simple-mode palette missing leaf %q", id)
		}
	}
	for _, id := range []string{
		"cli.actions",
		"cli.help",
		"cli.version",
		"cli.completion.zsh",
		"cli.sandbox.task.query",
		"cli.sandbox.task.view",
		"cli.sandbox.task.send",
	} {
		if have[id] {
			t.Errorf("simple-mode palette should not contain %q after pruning", id)
		}
	}
}

func formatEntries(entries []simpleListEntry) string {
	labels := make([]string, 0, len(entries))
	for _, entry := range entries {
		labels = append(labels, entry.Label)
	}
	return strings.Join(labels, ", ")
}

func simpleEntryIndex(t *testing.T, entries []simpleListEntry, label string) int {
	t.Helper()
	for i, entry := range entries {
		if entry.Label == label {
			return i
		}
	}
	t.Fatalf("entry %q not found in %s", label, formatEntries(entries))
	return -1
}

// enterManage drills the simple navigator into the top-level "manage" group,
// which now parents the gateway/target/router/task command groups.
func enterManage(t *testing.T, m Model) Model {
	t.Helper()
	m.simpleRow = simpleEntryIndex(t, m.simpleVisibleEntries(), "manage")
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return model.(Model)
}
