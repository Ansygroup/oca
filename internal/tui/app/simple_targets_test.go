// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

func TestTickIncrementsAnimFrame(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})

	before := model.(Model).simpleAnimFrame
	model, _ = model.Update(TickMsg(time.Now()))
	after := model.(Model).simpleAnimFrame

	if after != before+1 {
		t.Fatalf("simpleAnimFrame = %d, want %d", after, before+1)
	}
}

func TestSandboxStatusMapping(t *testing.T) {
	cases := []struct {
		in   state.SandboxState
		want nodeStatus
	}{
		{state.SandboxProvisioning, statusWorking},
		{state.SandboxPulling, statusWorking},
		{state.SandboxBootstrapping, statusWorking},
		{state.SandboxReady, statusReady},
		{state.SandboxFailed, statusFailed},
		{state.SandboxDestroying, statusDestroying},
		{state.SandboxState(""), statusIdle},
	}
	for _, c := range cases {
		if got := sandboxStatus(c.in); got != c.want {
			t.Errorf("sandboxStatus(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestVMStatusMapping(t *testing.T) {
	cases := []struct {
		ssh   state.SSHState
		agent state.AgentState
		want  nodeStatus
	}{
		{state.SSHUp, state.AgentInstalled, statusReady},
		{state.SSHTesting, state.AgentMissing, statusWorking},
		{state.SSHUp, state.AgentInstalling, statusWorking},
		{state.SSHUp, state.AgentRemoving, statusWorking},
		{state.SSHDown, state.AgentInstalled, statusFailed},
		{state.SSHUp, state.AgentFailed, statusFailed},
		{state.SSHUnknown, state.AgentMissing, statusIdle},
	}
	for _, c := range cases {
		if got := vmStatus(c.ssh, c.agent); got != c.want {
			t.Errorf("vmStatus(%q,%q) = %v, want %v", c.ssh, c.agent, got, c.want)
		}
	}
}

func TestBindingLinkKindMapping(t *testing.T) {
	cases := []struct {
		statuses []string
		want     linkKind
	}{
		{nil, linkNone},
		{[]string{"active"}, linkActive},
		{[]string{"pending"}, linkPending},
		{[]string{"active", "pending"}, linkPending},
		{[]string{"error"}, linkError},
		{[]string{"active", "error"}, linkError},
		{[]string{"pending", "error"}, linkError},
		{[]string{"pending", "active", "error"}, linkError},
	}
	for _, c := range cases {
		if got := bindingLinkKind(c.statuses); got != c.want {
			t.Errorf("bindingLinkKind(%v) = %v, want %v", c.statuses, got, c.want)
		}
	}
}

func TestStatusGlyphRaw(t *testing.T) {
	cases := []struct {
		st    nodeStatus
		frame int
		want  string
	}{
		{statusReady, 0, "●"},
		{statusFailed, 0, "✕"},
		{statusIdle, 0, "◌"},
		{statusDestroying, 0, "◍"},
		{statusWorking, 0, "◐"},
		{statusWorking, 1, "◓"},
		{statusWorking, 2, "◑"},
		{statusWorking, 3, "◒"},
		{statusWorking, 4, "◐"},
	}
	for _, c := range cases {
		if got := statusGlyph(c.st, c.frame).ch; got != c.want {
			t.Errorf("statusGlyph(%v,%d).ch = %q, want %q", c.st, c.frame, got, c.want)
		}
	}
}

func TestPacketIndexMoves(t *testing.T) {
	got := []int{packetIndex(0, 4), packetIndex(1, 4), packetIndex(4, 4)}
	want := []int{0, 1, 0}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("packetIndex case %d = %d, want %d", i, got[i], want[i])
		}
	}
	if packetIndex(0, 0) != 0 {
		t.Errorf("packetIndex with zero length must be 0")
	}
}

func targetsModel(t *testing.T, snap state.Snapshot) Model {
	t.Helper()
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(snap))
	return model.(Model)
}

func TestPairLinkKind(t *testing.T) {
	snap := state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx1", State: state.SandboxReady}},
		BYOVMs:    []state.BYOVM{{ID: "vm1", SSH: state.SSHUp, Agent: state.AgentInstalled}},
		Bindings: []state.Binding{
			{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleTerminal, Status: state.BindingActive},
		},
	}
	m := targetsModel(t, snap)
	if got := m.pairLinkKind(targetPair{SandboxID: "sbx1", VMID: "vm1"}); got != linkActive {
		t.Fatalf("pairLinkKind = %v, want linkActive", got)
	}
}

func TestPairActiveTask(t *testing.T) {
	snap := state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx1", State: state.SandboxReady}},
		BYOVMs:    []state.BYOVM{{ID: "vm1", SSH: state.SSHUp, Agent: state.AgentInstalled}},
		Bindings:  []state.Binding{{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleTerminal, Status: state.BindingActive}},
		Tasks: []state.Task{
			{RunID: "r-old", SandboxID: "sbx1", Status: state.TaskDone},
			{RunID: "r-run", SandboxID: "sbx1", Status: state.TaskRunning},
		},
	}
	m := targetsModel(t, snap)
	task := m.pairActiveTask(targetPair{SandboxID: "sbx1", VMID: "vm1"})
	if task == nil || task.RunID != "r-run" {
		t.Fatalf("pairActiveTask = %v, want r-run", task)
	}
	none := m.pairActiveTask(targetPair{SandboxID: "sbx-missing", VMID: "vm1"})
	if none != nil {
		t.Fatalf("pairActiveTask for missing sandbox = %v, want nil", none)
	}
}

func readyPairSnapshot() state.Snapshot {
	return state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx1", Name: "sbx1", State: state.SandboxReady}},
		BYOVMs:    []state.BYOVM{{ID: "vm1", Name: "vm1", SSH: state.SSHUp, Agent: state.AgentInstalled}},
		Bindings: []state.Binding{
			{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleTerminal, Status: state.BindingActive},
			{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleBrowser, Status: state.BindingActive},
			{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleCUA, Status: state.BindingActive},
		},
	}
}

func TestRenderTargetPipelineRowActive(t *testing.T) {
	m := targetsModel(t, readyPairSnapshot())
	pair := targetPair{SandboxID: "sbx1", VMID: "vm1"}
	out := ansi.Strip(m.renderTargetPipelineRow(1, pair, false, 10, 10, 80))
	// A fully-ready pair with no in-flight task reads "idle" (pairRosterStatus
	// convention: ready and waiting for work).
	for _, want := range []string{"sbx1", "vm1", "▶", "idle"} {
		if !strings.Contains(out, want) {
			t.Errorf("active row missing %q; got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "[") {
		t.Errorf("rows should no longer carry an abbreviated role tag; got:\n%s", out)
	}
	if strings.Contains(out, "▸") {
		t.Errorf("unfocused row must not carry the ▸ marker; got:\n%s", out)
	}
}

func TestRenderTargetPipelineRowSSHDown(t *testing.T) {
	snap := state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx1", Name: "sbx1", State: state.SandboxReady}},
		BYOVMs:    []state.BYOVM{{ID: "vm1", Name: "vm1", SSH: state.SSHDown, Agent: state.AgentInstalled}},
		Bindings:  []state.Binding{{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleTerminal, Status: state.BindingActive}},
	}
	m := targetsModel(t, snap)
	out := ansi.Strip(m.renderTargetPipelineRow(1, targetPair{SandboxID: "sbx1", VMID: "vm1"}, false, 10, 10, 80))
	if !strings.Contains(out, "ssh down") {
		t.Errorf("ssh-down row should carry the 'ssh down' label; got:\n%s", out)
	}
	if !strings.Contains(out, "✕") {
		t.Errorf("ssh-down row should show the ✕ vm glyph; got:\n%s", out)
	}
}

func TestRenderTargetPipelineRowUnlinked(t *testing.T) {
	snap := state.Snapshot{
		Sandboxes: []state.Sandbox{{ID: "sbx1", Name: "sbx1", State: state.SandboxReady}},
		BYOVMs:    []state.BYOVM{{ID: "vm1", Name: "vm1", SSH: state.SSHUp, Agent: state.AgentInstalled}},
	}
	m := targetsModel(t, snap)
	out := ansi.Strip(m.renderTargetPipelineRow(1, targetPair{SandboxID: "sbx1", VMID: "vm1"}, false, 10, 10, 80))
	if !strings.Contains(out, "┄┄┄▶") {
		t.Errorf("unlinked row should show a muted dashed arrow; got:\n%s", out)
	}
	if strings.Contains(out, "[") {
		t.Errorf("unlinked row should not show a role tag; got:\n%s", out)
	}
}

func TestRenderTargetPipelineRowSpellsRolesOnlyWhenFocused(t *testing.T) {
	m := targetsModel(t, readyPairSnapshot())
	pair := targetPair{SandboxID: "sbx1", VMID: "vm1"}

	focused := ansi.Strip(m.renderTargetPipelineRow(1, pair, true, 10, 10, 120))
	if !strings.Contains(focused, "terminal·browser·computer") {
		t.Errorf("focused active row should spell out roles; got:\n%s", focused)
	}
	if !strings.Contains(focused, "▸") {
		t.Errorf("focused row should carry the ▸ marker; got:\n%s", focused)
	}

	unfocused := ansi.Strip(m.renderTargetPipelineRow(1, pair, false, 10, 10, 120))
	if strings.Contains(unfocused, "terminal·browser·computer") {
		t.Errorf("unfocused row must not spell out roles; got:\n%s", unfocused)
	}
	if strings.Contains(unfocused, "[") {
		t.Errorf("no row should carry an abbreviated role tag anymore; got:\n%s", unfocused)
	}
}

func TestRenderTargetPipelineRowAnimatesActiveTask(t *testing.T) {
	snap := readyPairSnapshot()
	snap.Tasks = []state.Task{{RunID: "r1", SandboxID: "sbx1", Status: state.TaskRunning}}
	m := targetsModel(t, snap) // frame 0
	pair := targetPair{SandboxID: "sbx1", VMID: "vm1"}

	active := ansi.Strip(m.renderTargetPipelineRow(1, pair, false, 10, 10, 80))
	if !strings.Contains(active, busySpinner(0)) {
		t.Errorf("active-task row should animate a packet (%q) along the arrow; got:\n%s", busySpinner(0), active)
	}

	idle := ansi.Strip(targetsModel(t, readyPairSnapshot()).renderTargetPipelineRow(1, pair, false, 10, 10, 80))
	for _, b := range busyCycle {
		if strings.Contains(idle, b) {
			t.Errorf("idle row must not animate a packet (%q); got:\n%s", b, idle)
		}
	}
}

func multiPairSnapshot() state.Snapshot {
	snap := state.Snapshot{}
	for i := 1; i <= 4; i++ {
		sid := fmt.Sprintf("sbx%d", i)
		vid := fmt.Sprintf("vm%d", i)
		snap.Sandboxes = append(snap.Sandboxes, state.Sandbox{ID: sid, Name: sid, State: state.SandboxReady})
		snap.BYOVMs = append(snap.BYOVMs, state.BYOVM{ID: vid, Name: vid, SSH: state.SSHUp, Agent: state.AgentInstalled})
		snap.Bindings = append(snap.Bindings, state.Binding{SandboxID: sid, VMID: vid, Role: state.RoleTerminal, Status: state.BindingActive})
	}
	return snap
}

func TestRenderTargetPipelineMarksFocused(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	pairs := m.targetPairs()
	out := m.renderTargetPipeline(pairs, pairs[1], 60, 8)
	sawFocus := false
	for _, ln := range strings.Split(out, "\n") {
		hasMarker := strings.Contains(ln, "▸")
		isSbx2 := strings.Contains(ln, "sbx2")
		if hasMarker && !isSbx2 {
			t.Errorf("▸ marker on a non-focused row: %q", ln)
		}
		if isSbx2 {
			if !hasMarker {
				t.Errorf("focused row sbx2 missing ▸ marker: %q", ln)
			}
			sawFocus = true
		}
	}
	if !sawFocus {
		t.Fatalf("focused row sbx2 not found:\n%s", out)
	}
}

// TestRenderTargetPipelineSelectionDoesNotShiftRows guards the regression where
// boxing the selected row added/removed lines and shoved the whole list up or
// down as the selection moved. Every row must stay on the same line regardless
// of which row is selected.
func TestRenderTargetPipelineSelectionDoesNotShiftRows(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	pairs := m.targetPairs()
	const width, height = 60, 12

	lineOf := func(rendered, name string) int {
		for i, ln := range strings.Split(rendered, "\n") {
			if strings.Contains(ln, name) {
				return i
			}
		}
		return -1
	}

	out0 := ansi.Strip(m.renderTargetPipeline(pairs, pairs[0], width, height))
	out1 := ansi.Strip(m.renderTargetPipeline(pairs, pairs[1], width, height))

	if a, b := strings.Count(out0, "\n"), strings.Count(out1, "\n"); a != b {
		t.Fatalf("line count changed with selection: %d vs %d\n--- sel0 ---\n%s\n--- sel1 ---\n%s", a, b, out0, out1)
	}
	for _, name := range []string{"sbx1", "sbx2", "sbx3", "sbx4"} {
		if got0, got1 := lineOf(out0, name), lineOf(out1, name); got0 != got1 {
			t.Errorf("row %q moved when selection changed: line %d -> %d", name, got0, got1)
		}
	}
}

// TestRenderTargetPipelineSelectedRowIsFullWidthBar verifies the selected row is
// repainted as a highlight bar that spans the full content width.
func TestRenderTargetPipelineSelectedRowIsFullWidthBar(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	pairs := m.targetPairs()
	const width = 60
	for _, ln := range strings.Split(m.renderTargetPipeline(pairs, pairs[1], width, 12), "\n") {
		if strings.Contains(ansi.Strip(ln), "sbx2") {
			if got := ui.Width(ansi.Strip(ln)); got != width {
				t.Fatalf("selected row bar should span full width %d, got %d: %q", width, got, ansi.Strip(ln))
			}
			return
		}
	}
	t.Fatal("selected row sbx2 not found")
}

func TestRenderTargetPipelineWindowsOverflow(t *testing.T) {
	snap := state.Snapshot{}
	for i := 1; i <= 12; i++ {
		sid := fmt.Sprintf("sbx%d", i)
		vid := fmt.Sprintf("vm%d", i)
		snap.Sandboxes = append(snap.Sandboxes, state.Sandbox{ID: sid, Name: sid, State: state.SandboxReady})
		snap.BYOVMs = append(snap.BYOVMs, state.BYOVM{ID: vid, Name: vid, SSH: state.SSHUp, Agent: state.AgentInstalled})
		snap.Bindings = append(snap.Bindings, state.Binding{SandboxID: sid, VMID: vid, Role: state.RoleTerminal, Status: state.BindingActive})
	}
	m := targetsModel(t, snap)
	pairs := m.targetPairs()
	const height = 6
	out := m.renderTargetPipeline(pairs, pairs[0], 60, height)

	lines := strings.Split(out, "\n")
	if len(lines) > height {
		t.Errorf("pipeline exceeded height budget %d: got %d lines:\n%s", height, len(lines), out)
	}
	if !strings.Contains(out, "+") {
		t.Errorf("overflow pipeline should show a +N marker; got:\n%s", out)
	}
	if !strings.Contains(out, "sbx1") {
		t.Errorf("focused-at-top pipeline should include sbx1; got:\n%s", out)
	}
}

func TestRenderTargetPipelineStatusLabels(t *testing.T) {
	snap := state.Snapshot{
		Sandboxes: []state.Sandbox{
			{ID: "sbx1", Name: "sbx1", State: state.SandboxReady},
			{ID: "sbx2", Name: "sbx2", State: state.SandboxReady},
			{ID: "sbx3", Name: "sbx3", State: state.SandboxReady},
			{ID: "sbx4", Name: "sbx4", State: state.SandboxReady},
		},
		BYOVMs: []state.BYOVM{
			{ID: "vm1", Name: "vm1", SSH: state.SSHUp, Agent: state.AgentInstalled},
			{ID: "vm2", Name: "vm2", SSH: state.SSHUp, Agent: state.AgentInstalled},
			{ID: "vm3", Name: "vm3", SSH: state.SSHDown, Agent: state.AgentFailed},
			{ID: "vm4", Name: "vm4", SSH: state.SSHUp, Agent: state.AgentInstalled},
		},
		Bindings: []state.Binding{
			{SandboxID: "sbx1", VMID: "vm1", Role: state.RoleTerminal, Status: state.BindingActive},
			{SandboxID: "sbx2", VMID: "vm2", Role: state.RoleBrowser, Status: state.BindingActive},
			{SandboxID: "sbx3", VMID: "vm3", Role: state.RoleTerminal, Status: state.BindingActive},
			{SandboxID: "sbx4", VMID: "vm4", Role: state.RoleCUA, Status: state.BindingActive},
		},
		Tasks: []state.Task{
			{RunID: "r1", SandboxID: "sbx1", Status: state.TaskExecuting},
			{RunID: "r4", SandboxID: "sbx4", Status: state.TaskQueued},
		},
	}
	m := targetsModel(t, snap)
	pairs := m.targetPairs()
	out := ansi.Strip(m.renderTargetPipeline(pairs, pairs[0], 60, 8))
	for _, want := range []string{"run", "idle", "ssh down", "queued"} {
		if !strings.Contains(out, want) {
			t.Errorf("pipeline missing status label %q; got:\n%s", want, out)
		}
	}
}

func TestRenderSimpleTargetsTitleAndRows(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	out := ansi.Strip(m.renderSimpleTargets(80, 24))
	if !strings.Contains(out, "Targets (4)") {
		t.Errorf("panel should title-count the targets; got:\n%s", out)
	}
	if !strings.Contains(out, "sbx2") || !strings.Contains(out, "vm2") {
		t.Errorf("panel should list the target rows; got:\n%s", out)
	}
}

func TestRenderTargetPipelineShowsSandboxInterface(t *testing.T) {
	snap := state.Snapshot{
		Sandboxes: []state.Sandbox{
			{ID: "sbx-lite", Name: "lite-box", Interface: "lite", State: state.SandboxReady},
			{ID: "sbx-regular", Name: "regular-box", Interface: "regular", State: state.SandboxReady},
		},
		BYOVMs: []state.BYOVM{
			{ID: "vm-lite", Name: "lite-vm", SSH: state.SSHUp, Agent: state.AgentInstalled},
			{ID: "vm-regular", Name: "regular-vm", SSH: state.SSHUp, Agent: state.AgentInstalled},
		},
		Bindings: []state.Binding{
			{SandboxID: "sbx-lite", VMID: "vm-lite", Role: state.RoleTerminal, Status: state.BindingActive},
			{SandboxID: "sbx-regular", VMID: "vm-regular", Role: state.RoleTerminal, Status: state.BindingActive},
		},
	}
	m := targetsModel(t, snap)
	pairs := m.targetPairs()
	out := ansi.Strip(m.renderTargetPipeline(pairs, pairs[0], 100, 8))
	for _, want := range []string{"● lite", "● regular"} {
		if !strings.Contains(out, want) {
			t.Fatalf("target pipeline missing %q:\n%s", want, out)
		}
	}
}

func TestRenderSimpleTargetsSinglePair(t *testing.T) {
	m := targetsModel(t, readyPairSnapshot())
	if got := len(m.targetPairs()); got != 1 {
		t.Fatalf("expected exactly 1 pair, got %d", got)
	}
	out := ansi.Strip(m.renderSimpleTargets(80, 24))
	if !strings.Contains(out, "Targets (1)") {
		t.Errorf("single-pair panel should title-count the target; got:\n%s", out)
	}
	if !strings.Contains(out, "sbx1") {
		t.Errorf("single-pair panel should list the target row; got:\n%s", out)
	}
}

func TestRenderSimpleTargetsNoPairs(t *testing.T) {
	m := targetsModel(t, state.Snapshot{})
	out := ansi.Strip(m.renderSimpleTargets(80, 24))
	if strings.Contains(out, "Targets (") {
		t.Errorf("empty target set should not show a target count; got:\n%s", out)
	}
	if !strings.Contains(out, "(no targets)") {
		t.Errorf("empty target set should show the (no targets) hint; got:\n%s", out)
	}
}

func TestRosterFocusSelectionDrivesActiveTarget(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	m.simpleFocus = simpleSectionReserved
	pairs := m.targetPairs()

	var model tea.Model = m
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	m2 := model.(Model)

	if got := m2.selectedTargetPair(); got != pairs[1] {
		t.Fatalf("focused down should select pairs[1] %v, got %v", pairs[1], got)
	}
	if strings.TrimSpace(m2.toast) != "" {
		t.Errorf("roster navigation should be quiet, but a toast was set: %q", m2.toast)
	}
}

func TestRosterFocusSelectionWrapsBackward(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	m.simpleFocus = simpleSectionReserved
	pairs := m.targetPairs()
	// Selection starts at pairs[0]; up should wrap to the last pair.
	var model tea.Model = m
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyUp})
	got := model.(Model).selectedTargetPair()
	if got != pairs[len(pairs)-1] {
		t.Fatalf("focused up from first pair should wrap to last %v, got %v", pairs[len(pairs)-1], got)
	}
}

func TestRosterUnfocusedDoesNotSelect(t *testing.T) {
	m := targetsModel(t, multiPairSnapshot())
	m.simpleFocus = simpleSectionConfig
	before := m.selectedTargetPair()

	var model tea.Model = m
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	after := model.(Model).selectedTargetPair()

	if before != after {
		t.Fatalf("config-focused down must not change target selection: %v -> %v", before, after)
	}
}
