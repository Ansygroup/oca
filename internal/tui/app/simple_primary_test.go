// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

func TestDerivePrimaryActionSetupWhenNotReady(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	if got := m.derivePrimaryAction().kind; got != primarySetup {
		t.Fatalf("kind = %v, want primarySetup", got)
	}
}

func TestDerivePrimaryActionRunWhenReadyIdle(t *testing.T) {
	m := setupModel(t, readyTargetSnapshot())
	m = m.selectTarget("sbx1", "vm1")
	if got := m.derivePrimaryAction().kind; got != primaryRun {
		t.Fatalf("kind = %v, want primaryRun", got)
	}
}

func TestDerivePrimaryActionRunWhenTaskActive(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{{RunID: "run_1", Status: state.TaskRunning, SandboxID: "sbx1"}}
	m := setupModel(t, snap)
	m = m.selectTarget("sbx1", "vm1")
	if got := m.derivePrimaryAction().kind; got != primaryRun {
		t.Fatalf("primary should stay Run with an active task: kind = %v, want primaryRun", got)
	}
}

func TestDerivePrimaryActionSetupWhenNotReadyEvenWithActiveTask(t *testing.T) {
	m := setupModel(t, state.Snapshot{
		Tasks: []state.Task{{RunID: "run_x", Status: state.TaskQueued}},
	})
	if got := m.derivePrimaryAction().kind; got != primarySetup {
		t.Fatalf("primary should be Set up when not ready: kind = %v, want primarySetup", got)
	}
}

func TestRootEntriesStartWithPrimary(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	entries := m.simpleVisibleEntries()
	if len(entries) < 3 {
		t.Fatalf("root should have primary + setup wizard + manage, got %d", len(entries))
	}
	if entries[0].CommandID != primaryActionCmdID {
		t.Fatalf("entries[0] = %+v, want the primary row", entries[0])
	}
	if entries[1].Label != "setup wizard" || entries[2].Label != "manage" {
		t.Fatalf("menu rows after primary = %q,%q want setup wizard,manage", entries[1].Label, entries[2].Label)
	}
}

func TestPrimaryRowNotShownInsideManage(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.simplePath = []string{"manage"}
	for _, e := range m.simpleVisibleEntries() {
		if e.CommandID == primaryActionCmdID {
			t.Fatal("primary row should only appear at the root level")
		}
	}
}

func TestRenderRootShowsAccentedPrimaryLabel(t *testing.T) {
	m := setupModel(t, readyTargetSnapshot())
	m = m.selectTarget("sbx1", "vm1")

	styledLabel := m.simplePrimaryEntry().Label
	raw := m.renderSimpleRootList(60, 12)
	if !strings.Contains(raw, styledLabel) {
		t.Fatalf("root renderer must pass the styled primary label through unflattened (ui.SimpleList would re-style it)\nwant substring: %q\ngot:\n%s", styledLabel, raw)
	}
	if !strings.Contains(stripANSI(raw), "▶ Run task") {
		t.Fatalf("root config should render the Run task primary:\n%s", stripANSI(raw))
	}
}

func TestEnterPrimaryRunOpensTaskModal(t *testing.T) {
	m := setupModel(t, readyTargetSnapshot())
	m = m.selectTarget("sbx1", "vm1")
	m.simpleRow = 0 // primary row
	out, _, handled := m.handleSimpleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !handled {
		t.Fatal("enter on primary should be handled")
	}
	if out.(Model).commandID != "ui.task.run" {
		t.Fatalf("commandID = %q, want ui.task.run", out.(Model).commandID)
	}
}

func TestEnterPrimarySetupOpensOrchestrator(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.simpleRow = 0
	out, _, _ := m.handleSimpleKey(tea.KeyMsg{Type: tea.KeyEnter})
	got := out.(Model)
	if !got.simplePathIsSetup() {
		t.Fatalf("enter on Set up should open the setup orchestrator, path = %v", got.simplePath)
	}
}

func TestRootEntriesHidePrimaryWhileSelectedTargetTaskActive(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{{RunID: "run_9", Status: state.TaskRunning, SandboxID: "sbx1"}}
	m := setupModel(t, snap)
	m = m.selectTarget("sbx1", "vm1")
	entries := m.simpleVisibleEntries()
	if len(entries) < 1 {
		t.Fatal("root should show the active stop row")
	}
	if entries[0].CommandID == primaryActionCmdID {
		t.Fatalf("primary Run task row should be hidden while selected target has an active task: %+v", entries[0])
	}
	if entries[0].StopRunID != "run_9" {
		t.Fatalf("entries[0].StopRunID = %q, want run_9", entries[0].StopRunID)
	}
}

func TestStopRowsExistPerActiveTask(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{
		{RunID: "run_a", Status: state.TaskRunning, SandboxID: "sbx1"},
		{RunID: "run_b", Status: state.TaskExecuting, SandboxID: "sbx1"},
	}
	m := setupModel(t, snap)
	m = m.selectTarget("sbx1", "vm1")
	entries := m.simpleVisibleEntries()
	if len(entries) < 2 {
		t.Fatalf("want at least 2 stop rows, got %d entries", len(entries))
	}
	if entries[0].StopRunID != "run_a" || entries[1].StopRunID != "run_b" {
		t.Fatalf("stop rows = %q,%q want run_a,run_b", entries[0].StopRunID, entries[1].StopRunID)
	}
}

func TestStopRowScopedToSelectedTarget(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Sandboxes = append(snap.Sandboxes, state.Sandbox{ID: "sbx2", Name: "sbx2", State: state.SandboxReady})
	snap.BYOVMs = append(snap.BYOVMs, state.BYOVM{ID: "vm2", Name: "vm2", SSH: state.SSHUp, Agent: state.AgentInstalled})
	snap.Bindings = append(snap.Bindings, state.Binding{SandboxID: "sbx2", VMID: "vm2", Role: state.RoleTerminal, Status: state.BindingActive})
	snap.Tasks = []state.Task{
		{RunID: "run_s1", Status: state.TaskExecuting, SandboxID: "sbx1"},
		{RunID: "run_s2", Status: state.TaskExecuting, SandboxID: "sbx2"},
	}
	m := setupModel(t, snap)

	m = m.selectTarget("sbx1", "vm1")
	entries := m.simpleStopEntries()
	if len(entries) != 1 || entries[0].StopRunID != "run_s1" {
		t.Fatalf("selected sbx1 should show only run_s1, got %+v", entries)
	}

	m = m.selectTarget("sbx2", "vm2")
	entries = m.simpleStopEntries()
	if len(entries) != 1 || entries[0].StopRunID != "run_s2" {
		t.Fatalf("selected sbx2 should show only run_s2, got %+v", entries)
	}
}

func TestEnterStopRowRaisesConfirm(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{{RunID: "run_a", Status: state.TaskRunning, SandboxID: "sbx1"}}
	m := setupModel(t, snap)
	m = m.selectTarget("sbx1", "vm1")
	m.simpleRow = 0 // first stop row
	out, _, handled := m.handleSimpleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !handled {
		t.Fatal("enter on a stop row should be handled")
	}
	if got := out.(Model).simpleStopConfirm; got != "run_a" {
		t.Fatalf("stop confirm = %q, want run_a", got)
	}
}

func TestStopConfirmAbortsAndClears(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{{RunID: "run_5", Status: state.TaskRunning, SandboxID: "sbx1"}}
	m := setupModel(t, snap)
	m.simpleStopConfirm = "run_5"

	out, _ := m.handleSimpleStopConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	got := out.(Model)
	if got.simpleStopConfirm != "" {
		t.Fatalf("confirm should clear after y, got %q", got.simpleStopConfirm)
	}
}

func TestStopConfirmCancelKeepsTask(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.simpleStopConfirm = "run_5"
	out, _ := m.handleSimpleStopConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if out.(Model).simpleStopConfirm != "" {
		t.Fatal("confirm should clear after n")
	}
}

func TestStopConfirmAutoDismissesWhenTaskEnds(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{{RunID: "run_5", Status: state.TaskRunning, SandboxID: "sbx1"}}
	var model tea.Model = setupModel(t, snap)
	m := model.(Model)
	m.simpleStopConfirm = "run_5"

	// task completes -> no active task in the next snapshot
	done := readyTargetSnapshot()
	done.Tasks = []state.Task{{RunID: "run_5", Status: state.TaskDone, SandboxID: "sbx1"}}
	model, _ = m.Update(SnapshotMsg(done))
	if got := model.(Model).simpleStopConfirm; got != "" {
		t.Fatalf("confirm should auto-dismiss when the task ends, got %q", got)
	}
}

func TestStopConfirmAutoDismissesOnlyWhenConfirmedRunEnds(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{
		{RunID: "run_a", Status: state.TaskRunning, SandboxID: "sbx1"},
		{RunID: "run_b", Status: state.TaskRunning, SandboxID: "sbx1"},
	}
	var model tea.Model = setupModel(t, snap)
	m := model.(Model)
	m.simpleStopConfirm = "run_a"

	// run_a ends but run_b is still active -> confirm for run_a must clear.
	next := readyTargetSnapshot()
	next.Tasks = []state.Task{
		{RunID: "run_a", Status: state.TaskDone, SandboxID: "sbx1"},
		{RunID: "run_b", Status: state.TaskRunning, SandboxID: "sbx1"},
	}
	model, _ = m.Update(SnapshotMsg(next))
	if got := model.(Model).simpleStopConfirm; got != "" {
		t.Fatalf("confirm for run_a should clear when run_a ends, got %q", got)
	}
}

func TestStopConfirmSurvivesWhileConfirmedRunStillActive(t *testing.T) {
	snap := readyTargetSnapshot()
	snap.Tasks = []state.Task{
		{RunID: "run_a", Status: state.TaskRunning, SandboxID: "sbx1"},
		{RunID: "run_b", Status: state.TaskRunning, SandboxID: "sbx1"},
	}
	var model tea.Model = setupModel(t, snap)
	m := model.(Model)
	m.simpleStopConfirm = "run_b"

	// run_a ends but run_b (the confirmed run) is still active -> confirm stays.
	next := readyTargetSnapshot()
	next.Tasks = []state.Task{
		{RunID: "run_a", Status: state.TaskDone, SandboxID: "sbx1"},
		{RunID: "run_b", Status: state.TaskRunning, SandboxID: "sbx1"},
	}
	model, _ = m.Update(SnapshotMsg(next))
	if got := model.(Model).simpleStopConfirm; got != "run_b" {
		t.Fatalf("confirm for still-active run_b should survive, got %q", got)
	}
}

func TestStopConfirmHintsShowYesNo(t *testing.T) {
	m := setupModel(t, state.Snapshot{})
	m.simpleStopConfirm = "run_5"
	hints := m.simpleShortHelp()
	var labels []string
	for _, h := range hints {
		labels = append(labels, h.Key)
	}
	joined := strings.Join(labels, ",")
	if !strings.Contains(joined, "y") || !strings.Contains(joined, "n") {
		t.Fatalf("stop-confirm hints should include y/n, got %v", labels)
	}
}
