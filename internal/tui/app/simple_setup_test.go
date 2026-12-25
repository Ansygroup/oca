// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

func setupModel(t *testing.T, snap state.Snapshot) Model {
	t.Helper()
	var model tea.Model = New(state.NewRuntime())
	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 48})
	model, _ = model.Update(SnapshotMsg(snap))
	return model.(Model)
}

func readyTargetSnapshot() state.Snapshot {
	return state.Snapshot{
		Router:     "running",
		Gateway:    "connected",
		AuthStatus: "ok",
		Providers:  []state.Provider{{Name: "openai-prod", Type: "openai", Status: "ok"}},
		Routes:     []state.Route{{Alias: "noca/general"}},
		Sandboxes:  []state.Sandbox{{ID: "sbx1", Name: "sbx1", State: state.SandboxReady}},
		BYOVMs:     []state.BYOVM{{ID: "vm1", Name: "vm1", SSH: state.SSHUp, Agent: state.AgentInstalled}},
		Bindings:   []state.Binding{{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleTerminal, Status: state.BindingActive}},
	}
}

func stageByID(stages []setupStage, id string) setupStage {
	for _, s := range stages {
		if s.id == id {
			return s
		}
	}
	return setupStage{}
}

// configuredRouterSnapshot has a running, fully configured router (provider +
// route) but nothing past it, so the gateway stage is the first unfinished one.
func configuredRouterSnapshot() state.Snapshot {
	return state.Snapshot{
		Router:    "running",
		Providers: []state.Provider{{Name: "p", Type: "openai", Status: "ok"}},
		Routes:    []state.Route{{Alias: "noca/general"}},
	}
}

func TestSetupStagesEmptySnapshot(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	stages := m.setupStages()
	if len(stages) != 3 {
		t.Fatalf("want 3 stages, got %d", len(stages))
	}
	if got := stageByID(stages, setupStageGateway).status; got != checkpointCurrent {
		t.Errorf("gateway status = %q, want current", got)
	}
	if got := stageByID(stages, setupStageRouter).status; got != checkpointPending {
		t.Errorf("router status = %q, want pending", got)
	}
	if got := stageByID(stages, setupStageTarget).status; got != checkpointPending {
		t.Errorf("target status = %q, want pending", got)
	}
}

// With the gateway already up, a running-but-unconfigured router is not done:
// the merged router stage stays current (its action will open the wizard)
// instead of advancing to target.
func TestSetupStagesRouterRunningButUnconfiguredStaysCurrent(t *testing.T) {
	m := setupModel(t, state.Snapshot{Gateway: "connected", Router: "running"})
	stages := m.setupStages()
	if got := stageByID(stages, setupStageGateway).status; got != checkpointDone {
		t.Errorf("gateway status = %q, want done", got)
	}
	if got := stageByID(stages, setupStageRouter).status; got != checkpointCurrent {
		t.Errorf("router status = %q, want current (running but unconfigured)", got)
	}
	if got := stageByID(stages, setupStageRouter).action; got != routerSetupWizardCmdID {
		t.Errorf("router action = %q, want the setup wizard once the process is up", got)
	}
	if got := stageByID(stages, setupStageTarget).status; got != checkpointPending {
		t.Errorf("target status = %q, want pending", got)
	}
}

func TestSetupStagesConfiguredRouterAdvancesToGateway(t *testing.T) {
	m := setupModel(t, configuredRouterSnapshot())
	stages := m.setupStages()
	if got := stageByID(stages, setupStageRouter).status; got != checkpointDone {
		t.Errorf("router status = %q, want done", got)
	}
	if got := stageByID(stages, setupStageGateway).status; got != checkpointCurrent {
		t.Errorf("gateway status = %q, want current", got)
	}
}

func TestSetupStagesGatewayConnectedAdvancesToTarget(t *testing.T) {
	snap := configuredRouterSnapshot()
	snap.Gateway = "connected"
	m := setupModel(t, snap)
	stages := m.setupStages()
	if got := stageByID(stages, setupStageGateway).status; got != checkpointDone {
		t.Errorf("gateway status = %q, want done", got)
	}
	if got := stageByID(stages, setupStageTarget).status; got != checkpointCurrent {
		t.Errorf("target status = %q, want current", got)
	}
}

func TestSetupStagesAllReady(t *testing.T) {
	m := setupModel(t, readyTargetSnapshot())
	m = m.selectTarget("sbx1", "vm1")
	for _, s := range m.setupStages() {
		if s.status != checkpointDone {
			t.Errorf("stage %q status = %q, want done", s.id, s.status)
		}
	}
}

func TestSetupStagesProviderMissingKeyIsError(t *testing.T) {
	m := setupModel(t, state.Snapshot{
		Router:    "running",
		Gateway:   "connected",
		Providers: []state.Provider{{Name: "p", Type: "openai", Status: "missing"}},
	})
	if got := stageByID(m.setupStages(), setupStageRouter).status; got != setupStatusError {
		t.Errorf("router status = %q, want error (provider key missing)", got)
	}
}

func TestSetupStageDone(t *testing.T) {
	m := setupModel(t, configuredRouterSnapshot())
	if !m.setupStageDone(setupStageRouter) {
		t.Error("router should be done when running and configured")
	}
	if m.setupStageDone(setupStageTarget) {
		t.Error("target should not be done with no pair")
	}
}

func TestSetupStageDoneRequiresConfig(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running"})
	if m.setupStageDone(setupStageRouter) {
		t.Error("router should not be done while running but unconfigured")
	}
}

func TestDispatchSetupOrchestratorPushesPath(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	model, _ := m.dispatchCatalogCommand(setupOrchestratorCmdID)
	got := model.(Model)
	if !got.simplePathIsSetup() {
		t.Fatalf("dispatching the orchestrator should push the setup path; got %v", got.simplePath)
	}
	if got.simpleRow != 1 {
		t.Errorf("cursor should land on the Run all row, got %d", got.simpleRow)
	}
}

func TestSimpleSetupEntriesLayout(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.simplePath = []string{"setup wizard"}
	entries := m.simpleVisibleEntries()
	if len(entries) != 5 {
		t.Fatalf("want 5 entries (.., run all, 3 stages), got %d", len(entries))
	}
	if !entries[0].IsBack {
		t.Errorf("entry 0 should be the back row")
	}
	if entries[1].CommandID != setupRunAllCmdID {
		t.Errorf("entry 1 should be the run-all row, got %q", entries[1].CommandID)
	}
	if entries[2].CommandID != "cli.gateway.start" {
		t.Errorf("gateway stage action = %q, want cli.gateway.start", entries[2].CommandID)
	}
	if entries[3].CommandID != "cli.router.start" {
		t.Errorf("router stage action = %q, want cli.router.start (process down)", entries[3].CommandID)
	}
	if entries[4].CommandID != "target.create" {
		t.Errorf("target stage action = %q, want target.create", entries[4].CommandID)
	}
}

func TestSimpleSetupRouterEntryOpensWizardWhenRunning(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running"})
	m.simplePath = []string{"setup wizard"}
	entries := m.simpleVisibleEntries()
	if entries[3].CommandID != routerSetupWizardCmdID {
		t.Errorf("router stage action = %q, want the setup wizard once running", entries[3].CommandID)
	}
}

func TestRenderSimpleSetupChecklist(t *testing.T) {
	m := setupModel(t, configuredRouterSnapshot())
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 1 // Run all row
	out := stripANSI(m.renderSimpleSetupChecklist(48, 8))
	for _, want := range []string{"Run all", "● router", "◐ gateway", "○ target"} {
		if !strings.Contains(out, want) {
			t.Errorf("checklist missing %q; got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "provider + route") {
		t.Errorf("checklist should no longer list a separate provider + route stage; got:\n%s", out)
	}
}

func TestRenderSimpleConfigUsesChecklistForSetupPath(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.simplePath = []string{"setup wizard"}
	out := stripANSI(m.renderSimpleConfig(60, 16))
	if !strings.Contains(out, "Config · setup wizard") {
		t.Errorf("panel title should include the setup path; got:\n%s", out)
	}
	if !strings.Contains(out, "Run all") {
		t.Errorf("setup config pane should render the checklist; got:\n%s", out)
	}
}

func TestSimpleTreeHasSetupWizardAtRoot(t *testing.T) {
	first := simpleCommandTree()[0]
	if first.Label != "setup wizard" || first.CommandID != setupOrchestratorCmdID {
		t.Fatalf("first root node = %+v, want the setup orchestrator sentinel", first)
	}
}

func TestSetupEnterOnGatewayStageStartsGateway(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running"})
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 2 // gateway stage
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := model.(Model)
	if got.toast != "gateway start requested" {
		t.Fatalf("Enter on the gateway stage should start gateway, toast = %q", got.toast)
	}
	if got.setupRunAll {
		t.Error("single-stage Enter must not arm run-all")
	}
}

func TestSetupEnterOnRouterStageStartsRouterWhenDown(t *testing.T) {
	m := setupModel(t, state.Snapshot{Gateway: "connected"})
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 3 // router stage
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := model.(Model)
	if got.toast != "router start requested" {
		t.Fatalf("Enter on the router stage (down) should start the router, toast = %q", got.toast)
	}
	if got.hasWizard {
		t.Error("router stage should not open the wizard while the process is down")
	}
}

func TestSetupEnterOnRouterStageOpensWizardWhenRunning(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running"})
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 3 // router stage
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := model.(Model)
	if !got.hasWizard {
		t.Fatal("Enter on the router stage (running) should open the Router Setup wizard")
	}
	if got.setupRunAll {
		t.Error("single-stage Enter must not arm run-all")
	}
}

func TestSetupEnterOnTargetStageOpensForm(t *testing.T) {
	m := setupModel(t, readyTargetSnapshot())
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 4 // target stage
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := model.(Model)
	if got.commandID != "target.create" {
		t.Fatalf("Enter on the target stage should open target.create, got %q", got.commandID)
	}
}

func TestSetupEnterOnRunAllArmsSequencer(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running"})
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 1 // Run all row
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := model.(Model)
	if !got.setupRunAll {
		t.Fatal("Enter on Run all should arm the sequencer")
	}
}

func TestSetupAKeyArmsSequencer(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running"})
	m.simplePath = []string{"setup wizard"}
	m.simpleRow = 3 // anywhere in the setup view
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	got := model.(Model)
	if !got.setupRunAll {
		t.Fatal("'a' in the setup view should arm run-all")
	}
}

func TestRunAllAdvancesOnSnapshot(t *testing.T) {
	// Phase 1: nothing configured. Run-all starts the gateway first.
	m := setupModel(t, state.Snapshot{})
	m.simplePath = []string{"setup wizard"}
	m, _ = m.startSetupRunAll()
	if m.setupWaitStageID != setupStageGateway {
		t.Fatalf("first unfinished should be gateway, waiting on %q", m.setupWaitStageID)
	}
	if m.toast != "gateway start requested" {
		t.Fatalf("gateway stage should start the gateway first, toast = %q", m.toast)
	}

	// Phase 2: gateway connects. Advance to the router, which starts the process.
	var model tea.Model = m
	model, _ = model.Update(SnapshotMsg(state.Snapshot{Gateway: "connected"}))
	got := model.(Model)
	if got.setupWaitStageID != setupStageRouter {
		t.Fatalf("after gateway done, should advance to router; waiting on %q", got.setupWaitStageID)
	}
	if got.toast != "router start requested" {
		t.Fatalf("router stage should start the router, toast = %q", got.toast)
	}

	// Phase 3: the process comes up but is still unconfigured. The merged
	// router stage's action flips to the wizard, so run-all relaunches it.
	model = got
	model, _ = model.Update(SnapshotMsg(state.Snapshot{Gateway: "connected", Router: "running"}))
	got = model.(Model)
	if got.setupWaitStageID != setupStageRouter {
		t.Fatalf("router stage should still be in progress; waiting on %q", got.setupWaitStageID)
	}
	if !got.hasWizard {
		t.Fatal("run-all should open the Router Setup wizard once the process is up")
	}

	// Phase 4: provider + route land, completing the router stage. Advance to target.
	got.hasWizard = false
	model = got
	model, _ = model.Update(SnapshotMsg(state.Snapshot{
		Gateway:   "connected",
		Router:    "running",
		Providers: []state.Provider{{Name: "p", Type: "openai", Status: "ok"}},
		Routes:    []state.Route{{Alias: "noca/general"}},
	}))
	got = model.(Model)
	if got.setupWaitStageID != setupStageTarget {
		t.Fatalf("after router done, should advance to target; waiting on %q", got.setupWaitStageID)
	}
	if got.commandID != "target.create" {
		t.Fatalf("target stage should open target.create, got %q", got.commandID)
	}
}

func TestRunAllCompletes(t *testing.T) {
	m := setupModel(t, readyTargetSnapshot())
	m = m.selectTarget("sbx1", "vm1")
	m.simplePath = []string{"setup wizard"}
	m, _ = m.startSetupRunAll()
	if m.setupRunAll {
		t.Fatalf("all stages done should complete run-all immediately")
	}
	if m.toast != "setup complete" {
		t.Errorf("toast = %q, want 'setup complete'", m.toast)
	}
}

func TestRunAllStopsOnErrorStage(t *testing.T) {
	m := setupModel(t, state.Snapshot{
		Router:    "running",
		Gateway:   "connected",
		Providers: []state.Provider{{Name: "p", Type: "openai", Status: "missing"}},
	})
	m.simplePath = []string{"setup wizard"}
	m, _ = m.startSetupRunAll()
	if m.setupRunAll {
		t.Fatal("an errored stage must stop run-all")
	}
	if !strings.Contains(m.toast, "setup stopped") {
		t.Errorf("toast = %q, want a 'setup stopped' message", m.toast)
	}
}

func TestRunAllStopsWhenWizardCanceled(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running", Gateway: "connected"})
	m.simplePath = []string{"setup wizard"}
	m, _ = m.startSetupRunAll()
	if !m.hasWizard {
		t.Fatal("precondition: wizard should be open")
	}
	var model tea.Model = m
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got := model.(Model)
	if got.setupRunAll {
		t.Fatal("cancelling the wizard mid-run must stop run-all")
	}
}

func TestRunAllTimesOutWaitingForRouter(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.setupRunAll = true
	m.setupWaitStageID = setupStageRouter
	m.setupWaitFrames = setupWaitTimeoutFrames
	var model tea.Model = m
	model, _ = model.Update(TickMsg(time.Now()))
	got := model.(Model)
	if got.setupRunAll {
		t.Fatal("router that never comes up should time out run-all")
	}
	if !strings.Contains(got.toast, "timed out") {
		t.Errorf("toast = %q, want a timeout message", got.toast)
	}
}

func TestRunAllStopsWhenTargetFormCanceled(t *testing.T) {
	m := setupModel(t, state.Snapshot{
		Router:    "running",
		Gateway:   "connected",
		Providers: []state.Provider{{Name: "p", Type: "openai", Status: "ok"}},
		Routes:    []state.Route{{Alias: "noca/general"}},
	})
	m.simplePath = []string{"setup wizard"}
	m, _ = m.startSetupRunAll()
	if m.commandID != "target.create" {
		t.Fatalf("precondition: target form should be open, got commandID %q", m.commandID)
	}
	var model tea.Model = m
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got := model.(Model)
	if got.setupRunAll {
		t.Fatal("cancelling the target form mid-run must stop run-all")
	}
}

func TestSetupShortHelpHasSingleBackHint(t *testing.T) {
	m := setupModel(t, state.Snapshot{Router: "running", Gateway: "connected"})
	m.simplePath = []string{"setup wizard"}
	m.simpleFocus = simpleSectionConfig
	backCount := 0
	for _, h := range m.simpleShortHelp() {
		if h.Key == "esc" {
			backCount++
		}
	}
	if backCount != 1 {
		t.Fatalf("setup short help should have exactly one esc hint, got %d", backCount)
	}
}
