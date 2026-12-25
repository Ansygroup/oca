// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTaskFailureToastSurfacesRejectionReason(t *testing.T) {
	reason := "sandbox sbx1 already has active task t-old in state running; stop, destroy, or resume that task before starting t-new"
	evt := state.BridgeEvent{
		Kind:     "task.failed",
		Terminal: true,
		ExitCode: 1,
		Payload:  map[string]any{"error": reason},
	}
	got := taskFailureToast(evt)
	if !strings.HasPrefix(got, "task failed: ") {
		t.Fatalf("toast = %q, want it to start with 'task failed: '", got)
	}
	if !strings.Contains(got, "already has active task") {
		t.Fatalf("toast = %q, want it to include the harness rejection reason", got)
	}
}

func TestTaskFailureToastIgnoresNonTerminalAndSuccess(t *testing.T) {
	cases := []state.BridgeEvent{
		{Kind: "task.progress", Terminal: false},
		{Kind: "task.completed", Terminal: true},
		{Kind: "task.canceled", Terminal: true},
	}
	for _, evt := range cases {
		if got := taskFailureToast(evt); got != "" {
			t.Fatalf("taskFailureToast(%+v) = %q, want empty", evt, got)
		}
	}
}

// TestRenderFrames boots the runtime, drives the app model through a small
// sequence of scripted Bubbletea messages, and prints the rendered frames so
// we can eyeball composition without a real TTY.
func TestRenderFrames(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	termenv.SetDefaultOutput(termenv.NewOutput(os.Stdout, termenv.WithProfile(termenv.TrueColor)))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runtime := state.NewRuntime()
	go runtime.Run(ctx)
	time.Sleep(350 * time.Millisecond)

	m := New(runtime)
	var model tea.Model = m

	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	simple := stripANSI(model.View())
	if !strings.Contains(simple, "Config") || strings.Contains(firstLines(simple, 5), "Simple Mode") || strings.Contains(firstLines(simple, 5), "Sandboxes") {
		t.Fatalf("simple mode render should show the simple page without header tabs:\n%s", limitLines(simple, 24))
	}
	if strings.Contains(firstLines(simple, 2), "readiness ") {
		t.Errorf("header should not surface readiness chip (Progress panel covers it):\n%s", limitLines(simple, 4))
	}
	if !strings.Contains(firstLines(simple, 1), "v ") {
		t.Errorf("header should advertise CLI version chip:\n%s", limitLines(simple, 4))
	}
	if strings.Contains(firstLines(simple, 3), "sandbox: ") {
		t.Errorf("header should not carry sandbox chip in simple mode:\n%s", limitLines(simple, 5))
	}
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})

	tabs := []string{"1", "2", "3", "4", "5", "6"}
	for _, k := range tabs {
		model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
		view := model.View()
		if view == "" {
			t.Fatalf("tab %s rendered empty view", k)
		}
		stripped := stripANSI(view)
		lineCount := strings.Count(stripped, "\n")
		if lineCount < 5 {
			t.Errorf("tab %s: suspiciously short render (%d lines)", k, lineCount)
		}
		t.Logf("\n=== TAB %s (%d lines) ===\n%s\n",
			k, lineCount, limitLines(stripped, 55))
	}

	// Switch to Sandboxes, enter the VM-first editor, then advance to role
	// checkboxes. This verifies both panes render.
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	editorView := stripANSI(model.View())
	for _, want := range []string{"VMs", "Roles this VM can satisfy"} {
		if !strings.Contains(editorView, want) {
			t.Errorf("link editor render missing %q pane", want)
		}
	}
	t.Logf("\n=== SANDBOXES + EDITOR FOCUSED (roles column) ===\n%s\n",
		limitLines(editorView, 55))
}

func TestAllTabsRenderWithinViewportWidth(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	const width = 140
	model, _ = model.Update(tea.WindowSizeMsg{Width: width, Height: 44})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})

	for _, tab := range []string{"1", "2", "3", "4", "5", "6"} {
		model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tab)})
		view := model.View()
		for i, line := range strings.Split(view, "\n") {
			if got := ui.Width(line); got > width {
				t.Fatalf("tab %s line %d width = %d, want <= %d:\n%s", tab, i, got, width, limitLines(stripANSI(view), 55))
			}
		}
	}
}

func TestViewNeverOverflowsTerminalBounds(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	sizes := []struct{ w, h int }{
		{40, 20}, {30, 14}, {60, 24}, {110, 12}, {50, 16}, {25, 11},
	}
	for _, s := range sizes {
		model, _ = model.Update(tea.WindowSizeMsg{Width: s.w, Height: s.h})
		view := model.View()
		lines := strings.Split(view, "\n")
		if len(lines) > s.h {
			t.Errorf("size %dx%d: rendered %d lines, want <= %d", s.w, s.h, len(lines), s.h)
		}
		for i, line := range lines {
			if w := ui.Width(line); w > s.w {
				t.Errorf("size %dx%d: line %d width = %d, want <= %d", s.w, s.h, i, w, s.w)
			}
		}
	}
}

func TestAdvancedChromeReservesTabStripRow(t *testing.T) {
	model := New(state.NewRuntime())
	simpleChrome := model.chromeHeight()
	if simpleChrome != 5 {
		t.Fatalf("simple chrome height = %d, want 5 rows (identity + workspace + rule + 2 footer rows)", simpleChrome)
	}

	model.simpleMode = false
	advancedChrome := model.chromeHeight()
	if advancedChrome != 6 {
		t.Fatalf("advanced chrome height = %d, want 6 rows (simple chrome + dedicated tab strip row)", advancedChrome)
	}
	if advancedChrome != simpleChrome+1 {
		t.Fatalf("advanced chrome should add exactly one tab-strip row; simple=%d advanced=%d", simpleChrome, advancedChrome)
	}
}

func TestInferenceStatusRendersInFooter(t *testing.T) {
	runtime := state.NewRuntime()
	model := New(runtime)
	model.width = 140
	model.height = 44
	model.simpleMode = false
	model.active = 3
	now := time.Now().UTC()
	model.snap = state.Snapshot{
		Now: now,
		Logs: []state.LogLine{{
			Time:   now,
			Level:  state.LogInfo,
			Source: state.SourceInference,
			Msg:    "route test succeeded",
		}},
	}
	model.inference.SetSnapshot(model.snap)

	view := stripANSI(model.View())
	if !strings.Contains(view, "latest inference") {
		t.Fatalf("inference status should render in footer:\n%s", limitLines(view, 55))
	}
}

func TestHeaderBrandRendersAboveBodyWithoutSandboxChip(t *testing.T) {
	runtime := state.NewRuntime()
	model := New(runtime)
	model.width = 140
	model.height = 44
	model.simpleMode = false
	model.active = 2
	model.snap = state.Snapshot{
		Now:        time.Date(2026, 5, 20, 18, 10, 0, 0, time.UTC),
		AuthStatus: "ok",
		Router:     "running :8090",
		DefaultSbx: "grace-pipeline-20260520132317",
		Build:      "test",
	}

	view := stripANSI(model.View())
	lines := strings.Split(view, "\n")
	if len(lines) < 8 {
		t.Fatalf("rendered view too short:\n%s", view)
	}
	header := strings.Join(lines[:3], "\n")
	footer := strings.Join(lines[len(lines)-2:], "\n")
	if !strings.Contains(header, "NOCA CLI") {
		t.Fatalf("header missing NOCA brand:\n%s", header)
	}
	if strings.Contains(header, "sandbox:") || strings.Contains(header, "grace-pipeline-20260520132317") {
		t.Fatalf("header should not render sandbox row:\n%s", header)
	}
	if strings.Contains(footer, "NOCA CLI") {
		t.Fatalf("footer should not render NOCA brand:\n%s", footer)
	}
	if strings.Contains(footer, "sandbox: grace-pipeline-20260520132317") {
		t.Fatalf("footer should not add a sandbox context row:\n%s", footer)
	}
}

func TestHeaderUsesSnapshotBuildVersion(t *testing.T) {
	model := New(state.NewRuntime())
	model.width = 140
	model.height = 44
	model.snap = state.Snapshot{
		Now:        time.Date(2026, 5, 20, 18, 23, 19, 0, time.UTC),
		AuthStatus: "ok",
		Router:     "running :8090",
		DefaultSbx: "sbx-live",
		Build:      "0.3.7",
	}

	header := strings.Join(strings.Split(stripANSI(model.View()), "\n")[:3], "\n")
	if !strings.Contains(header, "NOCA CLI  v 0.3.7") {
		t.Fatalf("header should use snapshot build version:\n%s", header)
	}
	if strings.Contains(header, "v dev") {
		t.Fatalf("header should not fall back to dev when snapshot build is set:\n%s", header)
	}
}

func TestSimpleHeaderShowsMutedTargetAndTaskContext(t *testing.T) {
	model := New(state.NewRuntime())
	model.width = 140
	model.height = 44
	model.snap = state.Snapshot{
		Now:        time.Date(2026, 5, 20, 18, 23, 19, 0, time.UTC),
		AuthStatus: "ok",
		Router:     "running",
		DefaultSbx: "sbx-api-dev",
		Sandboxes:  []state.Sandbox{{ID: "sbx-api-dev", State: state.SandboxReady}},
		BYOVMs:     []state.BYOVM{{ID: "doc-vm", Name: "doc-vm", SSH: state.SSHUp}},
		Bindings: []state.Binding{{
			SandboxID: "sbx-api-dev",
			VMID:      "doc-vm",
			Role:      state.RoleTerminal,
			Status:    state.BindingActive,
		}},
		Build:       "dev",
		ActiveTasks: 0,
		Queued:      0,
	}

	lines := strings.Split(stripANSI(model.View()), "\n")
	if len(lines) < 2 {
		t.Fatalf("rendered view too short:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[0], "NOCA CLI  v dev") || !strings.Contains(lines[0], "router: running") || !strings.Contains(lines[0], "gateway: running") {
		t.Fatalf("identity row missing expected context:\n%s", lines[0])
	}
	if !strings.Contains(lines[1], "target: sbx-api-dev -> doc-vm") || !strings.Contains(lines[1], "task: 0 active · 0 queued") {
		t.Fatalf("workspace row missing target/task context:\n%s", lines[1])
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for index := 0; index < len(s); {
		if next, escaped := ansiEscapeEnd(s, index); escaped {
			index = next
			continue
		}
		b.WriteByte(s[index])
		index++
	}
	return b.String()
}

func TestStripANSIDropsTrailingEscape(t *testing.T) {
	if got := stripANSI("ready\x1b"); got != "ready" {
		t.Fatalf("stripANSI() = %q, want %q", got, "ready")
	}
}

func ansiEscapeEnd(value string, index int) (int, bool) {
	if value[index] != 0x1b {
		return index, false
	}
	if index+1 >= len(value) {
		return len(value), true
	}
	next := index + 1
	switch value[next] {
	case '[':
		return ansiControlSequenceEnd(value, next+1), true
	case '(', ')':
		return min(next+2, len(value)), true
	default:
		return next + 1, true
	}
}

func ansiControlSequenceEnd(value string, index int) int {
	for index < len(value) && (value[index] < '@' || value[index] > '~') {
		index++
	}
	if index < len(value) {
		index++
	}
	return index
}

func limitLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

func firstLines(s string, n int) string {
	return limitLines(s, n)
}

func hasHint(hints []ui.KeyHint, key, desc string) bool {
	for _, hint := range hints {
		if hint.Key == key && hint.Desc == desc {
			return true
		}
	}
	return false
}

func TestOverlays(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	termenv.SetDefaultOutput(termenv.NewOutput(os.Stdout, termenv.WithProfile(termenv.TrueColor)))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime := state.NewRuntime()
	go runtime.Run(ctx)
	time.Sleep(350 * time.Millisecond)

	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	// Open palette (Ctrl+K).
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	paletteView := model.View()
	if !strings.Contains(stripANSI(paletteView), "Command Palette") &&
		!strings.Contains(stripANSI(paletteView), "palette") &&
		!strings.Contains(stripANSI(paletteView), "Go to") {
		t.Errorf("palette render missing expected tokens:\n%s", limitLines(stripANSI(paletteView), 30))
	}
	t.Logf("\n=== PALETTE ===\n%s\n", limitLines(stripANSI(paletteView), 35))

	// Close palette, open help.
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	helpView := model.View()
	if !strings.Contains(stripANSI(helpView), "Help") &&
		!strings.Contains(stripANSI(helpView), "Global") {
		t.Errorf("help render missing expected tokens:\n%s", limitLines(stripANSI(helpView), 30))
	}
	t.Logf("\n=== HELP ===\n%s\n", limitLines(stripANSI(helpView), 45))
}

func TestSandboxFormDigitInputDoesNotSwitchTabs(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})

	for _, r := range "aaaabbbb3" {
		model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}

	m := model.(Model)
	if m.active != 1 {
		t.Fatalf("active tab = %d, want 1 (Sandboxes)", m.active)
	}
	view := stripANSI(model.View())
	if !strings.Contains(view, "aaaabbbb3") {
		t.Fatalf("sandbox form did not retain numeric input:\n%s", limitLines(view, 30))
	}
}

func TestVMFormDigitInputDoesNotSwitchTabs(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("down")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})

	for _, r := range "vm-lab-3" {
		model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}

	m := model.(Model)
	if m.active != 2 {
		t.Fatalf("active tab = %d, want 2 (VMs)", m.active)
	}
	view := stripANSI(model.View())
	if !strings.Contains(view, "vm-lab-3") {
		t.Fatalf("VM form did not retain numeric input:\n%s", limitLines(view, 30))
	}
}

func TestInferenceTabConsumesTabForPaneFocus(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})

	m := model.(Model)
	if m.active != 3 {
		t.Fatalf("active tab = %d, want 3 (Inference)", m.active)
	}
	help := m.currentShortHelp()
	found := false
	for _, hint := range help {
		if hint.Key == "Tab" && hint.Desc == "focus routes" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("inference Tab did not move focus to providers; help = %#v", help)
	}
}

func TestAdvancedTabNavigationShortcutsAreConsistent(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})

	m := model.(Model)
	for _, hidden := range []ui.KeyHint{
		ui.Hint("PgUp/PgDn", "logs"),
		ui.Hint("⇧←/⇧→", "scroll logs"),
		ui.Hint("End", "follow logs"),
		ui.Hint("1-6", "tabs"),
		ui.Hint("Tab/⇧Tab", "tabs"),
	} {
		if hasHint(m.currentShortHelp(), hidden.Key, hidden.Desc) {
			t.Fatalf("advanced footer should stay concise, found %s %s in %#v", hidden.Key, hidden.Desc, m.currentShortHelp())
		}
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = model.(Model)
	if m.active != 1 {
		t.Fatalf("Tab from Tasks active tab = %d, want 1 (Sandboxes)", m.active)
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m = model.(Model)
	if m.active != 1 {
		t.Fatalf("Shift+Tab in Sandboxes should stay local, active tab = %d, want 1", m.active)
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("6")})
	m = model.(Model)
	if m.active != 5 {
		t.Fatalf("numeric tab shortcut active tab = %d, want 5 (Settings)", m.active)
	}
}

func TestHeaderUsesGatewayStatusOverRouterStatus(t *testing.T) {
	model := New(state.NewRuntime())
	model.width = 120
	model.height = 32
	model.snap = state.Snapshot{
		AuthStatus: "ok",
		Gateway:    "connected",
		Router:     "stopped :8090",
		Build:      "dev",
	}

	lines := strings.Split(stripANSI(model.View()), "\n")
	if len(lines) == 0 {
		t.Fatal("rendered view was empty")
	}
	if !strings.Contains(lines[0], "gateway: connected") {
		t.Fatalf("header did not use gateway status:\n%s", lines[0])
	}
	if strings.Contains(lines[0], "gateway: stopped") {
		t.Fatalf("header used router status for gateway:\n%s", lines[0])
	}
}

func TestInferenceShiftTabUsesLocalPaneFocus(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftTab})

	m := model.(Model)
	if m.active != 3 {
		t.Fatalf("Shift+Tab in Inference active tab = %d, want 3", m.active)
	}
	if !hasHint(m.currentShortHelp(), "Tab", "focus routes") {
		t.Fatalf("inference Shift+Tab should move local focus to providers; help = %#v", m.currentShortHelp())
	}
}

func TestVMConfirmRemoveKeepsExclusiveFocus(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)

	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	model, _ = model.Update(SnapshotMsg(state.Snapshot{
		Now: time.Now().UTC(),
		BYOVMs: []state.BYOVM{{
			ID:   "vm-live",
			Name: "vm-live",
			Host: "127.0.0.1",
			Port: 22,
			User: "ubuntu",
		}},
	}))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})

	m := model.(Model)
	if m.active != 2 {
		t.Fatalf("VM remove confirm should keep numeric key local, active tab = %d, want 2", m.active)
	}
	if !m.currentTabCapturesGlobalKeys() {
		t.Fatal("VM remove confirmation should capture global keys")
	}
}

func TestFooterIncludesQuitHint(t *testing.T) {
	runtime := state.NewRuntime()
	var model tea.Model = New(runtime)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	model, _ = model.Update(SnapshotMsg(runtime.Snapshot()))

	found := false
	for _, hint := range model.(Model).currentShortHelp() {
		if hint.Key == "q" && hint.Desc == "quit" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("footer help missing quit hint: %#v", model.(Model).currentShortHelp())
	}
}

func TestFooterRendersOnlyHintsAndTime(t *testing.T) {
	model := New(state.NewRuntime())
	model.width = 140
	model.height = 44
	model.snap = state.Snapshot{
		Now:        time.Date(2026, 5, 20, 18, 23, 19, 0, time.UTC),
		AuthStatus: "ok",
		Router:     "running :8090",
		DefaultSbx: "sbx-live",
		Build:      "dev",
	}

	lines := strings.Split(stripANSI(model.View()), "\n")
	footer := strings.Join(lines[len(lines)-2:], "\n")
	statusLine := lines[len(lines)-1]
	for _, banned := range []string{"NOCA CLI", "connected", "build dev"} {
		if strings.Contains(footer, banned) {
			t.Fatalf("footer should only show shortcuts and time, found %q:\n%s", banned, footer)
		}
	}
	for _, want := range []string{"q quit", "m advanced", "18:23:19Z"} {
		if !strings.Contains(statusLine, want) {
			t.Fatalf("footer status line missing %q:\n%s", want, statusLine)
		}
	}
}

func TestFooterEchoesLatestErrorLog(t *testing.T) {
	model := New(state.NewRuntime())
	model.width = 160
	model.height = 44
	model.simpleMode = false
	model.snap = state.Snapshot{
		Now: time.Date(2026, 5, 20, 18, 23, 19, 0, time.UTC),
		Logs: []state.LogLine{
			{Time: time.Date(2026, 5, 20, 18, 21, 0, 0, time.UTC), Level: state.LogInfo, Msg: "started"},
			{Time: time.Date(2026, 5, 20, 18, 22, 0, 0, time.UTC), Level: state.LogError, Msg: "authentication missing"},
		},
	}

	lines := strings.Split(stripANSI(model.View()), "\n")
	statusLine := lines[len(lines)-1]
	if !strings.Contains(statusLine, "Error: authentication missing") {
		t.Fatalf("footer should echo latest error:\n%s", statusLine)
	}
	if !strings.Contains(statusLine, "5 Logs") {
		t.Fatalf("footer error should include logs shortcut:\n%s", statusLine)
	}
}

func TestPaletteVMCommandsDispatchToVMTab(t *testing.T) {
	runtime := state.NewRuntime()

	model, _ := New(runtime).dispatchPaletteCmd(ui.PaletteCmd{ID: "new.byovm"})
	m := model.(Model)
	if m.active != 2 {
		t.Fatalf("active tab = %d, want 2 (VMs)", m.active)
	}
	if m.simpleMode {
		t.Fatal("new.byovm palette command should switch to advanced mode")
	}
	if !m.currentTabCapturesGlobalKeys() {
		t.Fatal("new.byovm palette command did not open the VM add chooser")
	}
	if !strings.Contains(stripANSI(m.byovm.Overlay()), "Add VM · choose kind") {
		t.Fatalf("VM add chooser overlay missing title:\n%s", stripANSI(m.byovm.Overlay()))
	}
}

func TestSandboxInspectDoesNotMoveLowerLogPane(t *testing.T) {
	now := time.Date(2026, 4, 24, 20, 6, 52, 0, time.UTC)
	snap := state.Snapshot{
		Now:        now,
		Router:     "inference.local",
		AuthStatus: "ok",
		DefaultSbx: "sbx-live",
		Build:      "test",
		Sandboxes: []state.Sandbox{{
			ID:           "sbx-live",
			Name:         "sbx-live",
			Image:        "noca-ubuntu-24.04",
			Region:       "local",
			Gateway:      "openshell",
			State:        state.SandboxReady,
			VCPUs:        8,
			RAMGi:        16,
			DiskGi:       80,
			BridgePort:   8765,
			CreatedAt:    now.Add(-time.Minute),
			StateEntered: now.Add(-30 * time.Second),
		}},
		Logs: []state.LogLine{
			{
				Time:   now.Add(-8 * time.Second),
				Level:  state.LogInfo,
				Source: state.SourceSandboxMgr,
				Msg:    "[progress] checking nvcr.io pull access for nvcr.io/noca:test",
				Fields: map[string]string{"sbx": "sbx-live"},
			},
			{
				Time:   now.Add(-4 * time.Second),
				Level:  state.LogInfo,
				Source: state.SourceSandboxMgr,
				Msg:    "sandbox created from TUI",
				Fields: map[string]string{"sbx": "sbx-live"},
			},
		},
	}

	var model tea.Model = New(state.NewRuntime())
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 49})
	model, _ = model.Update(SnapshotMsg(snap))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})

	before := stripANSI(model.View())
	beforePaneLine := lineIndexContaining(before, "Logs · sandbox sbx-live")
	if beforePaneLine < 0 {
		t.Fatalf("sandbox view missing lower log pane:\n%s", limitLines(before, 60))
	}
	if !strings.Contains(before, "checking nvcr.io pull access") {
		t.Fatalf("sandbox view missing contextual creation log:\n%s", limitLines(before, 60))
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	after := stripANSI(model.View())
	afterPaneLine := lineIndexContaining(after, "Logs · sandbox sbx-live")
	if afterPaneLine < 0 {
		t.Fatalf("inspect view missing lower log pane:\n%s", limitLines(after, 60))
	}
	if beforePaneLine != afterPaneLine {
		t.Fatalf("lower log pane moved from line %d to %d\nBEFORE:\n%s\nAFTER:\n%s",
			beforePaneLine, afterPaneLine, limitLines(before, 60), limitLines(after, 60))
	}
	if strings.Count(before, "\n") != strings.Count(after, "\n") {
		t.Fatalf("inspect changed rendered frame height: before=%d after=%d",
			strings.Count(before, "\n"), strings.Count(after, "\n"))
	}
	if !strings.Contains(after, "inspect") {
		t.Fatalf("inspect toggle did not render compact inspect detail:\n%s", limitLines(after, 60))
	}
}

func TestInferenceLowerPaneMirrorsRecentRequestTelemetry(t *testing.T) {
	now := time.Date(2026, 4, 25, 9, 30, 0, 0, time.UTC)
	snap := state.Snapshot{
		Now:        now,
		Router:     "running :8090",
		AuthStatus: "ok",
		Build:      "test",
		Routes: []state.Route{{
			Alias:      "noca/planning",
			ProviderID: state.ProviderNVIDIA,
			Model:      "aws/anthropic/bedrock-claude-opus-4-6",
		}},
		Recent: []state.RecentRequest{{
			Time:   now.Add(-3 * time.Second),
			Method: "POST",
			Path:   "/chat/completions",
			Alias:  "noca/planning",
			Model:  "aws/anthropic/bedrock-claude-opus-4-6",
			LatMS:  3278,
			Status: "2xx",
		}},
	}

	var model tea.Model = New(state.NewRuntime())
	model, _ = model.Update(tea.WindowSizeMsg{Width: 140, Height: 49})
	model, _ = model.Update(SnapshotMsg(snap))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})

	view := stripANSI(model.View())
	if !strings.Contains(view, "Logs · inference noca/planning") {
		t.Fatalf("inference view missing route-scoped log pane:\n%s", limitLines(view, 60))
	}
	if strings.Contains(view, "no matching logs yet") {
		t.Fatalf("inference lower log pane ignored recent request telemetry:\n%s", limitLines(view, 60))
	}
	if !strings.Contains(view, "POST /chat/completions") || !strings.Contains(view, "route=noca/planning") {
		t.Fatalf("inference lower log pane missing recent request details:\n%s", limitLines(view, 60))
	}
}

func TestLowerLogLineClampsLongOutputToOneTerminalRow(t *testing.T) {
	line := state.LogLine{
		Time:   time.Date(2026, 4, 25, 4, 10, 57, 0, time.UTC),
		Level:  state.LogWarn,
		Source: state.SourceBridge,
		RunID:  "run_0a50",
		Msg: strings.Repeat("2026-04-25 04:10:57.130 | WARNING | app.workflow.parallel_executor:stream_output:884 - ", 5) +
			"Navigation attempt failed because browser startup timeout " + strings.Repeat("x", 400),
		Fields: map[string]string{
			"model": "noca/cua",
			"phase": "executing",
			"sbx":   "cosmic-kernel-20260424222713",
		},
	}

	rendered := formatLowerLogLine(line, 120)
	if strings.Contains(stripANSI(rendered), "\n") {
		t.Fatalf("formatLowerLogLine rendered embedded newline: %q", stripANSI(rendered))
	}
	if got := ui.Width(rendered); got > 120 {
		t.Fatalf("formatLowerLogLine width = %d, want <= 120:\n%s", got, stripANSI(rendered))
	}
}

func lineIndexContaining(s, needle string) int {
	for i, line := range strings.Split(s, "\n") {
		if strings.Contains(line, needle) {
			return i
		}
	}
	return -1
}

func TestDefaultSandboxVMLinkStatus(t *testing.T) {
	cases := []struct {
		name string
		snap state.Snapshot
		want string
	}{
		{
			name: "no default sandbox",
			snap: state.Snapshot{},
			want: "-",
		},
		{
			name: "default sandbox not in snapshot",
			snap: state.Snapshot{DefaultSbx: "sbx-missing"},
			want: "unlinked",
		},
		{
			name: "default sandbox with no bindings",
			snap: state.Snapshot{
				DefaultSbx: "sbx-1",
				Sandboxes:  []state.Sandbox{{ID: "sbx-1"}},
			},
			want: "unlinked",
		},
		{
			name: "default sandbox with active binding",
			snap: state.Snapshot{
				DefaultSbx: "sbx-1",
				Sandboxes: []state.Sandbox{{
					ID:       "sbx-1",
					BoundVMs: []state.Binding{{Status: state.BindingActive}},
				}},
			},
			want: "linked",
		},
		{
			name: "default sandbox with pending-only bindings",
			snap: state.Snapshot{
				DefaultSbx: "sbx-1",
				Sandboxes: []state.Sandbox{{
					ID:       "sbx-1",
					BoundVMs: []state.Binding{{Status: state.BindingPending}, {Status: state.BindingError}},
				}},
			},
			want: "pending",
		},
		{
			name: "default sandbox with error-only bindings",
			snap: state.Snapshot{
				DefaultSbx: "sbx-1",
				Sandboxes: []state.Sandbox{{
					ID:       "sbx-1",
					BoundVMs: []state.Binding{{Status: state.BindingError}},
				}},
			},
			want: "error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultSandboxVMLinkStatus(tc.snap); got != tc.want {
				t.Fatalf("defaultSandboxVMLinkStatus = %q, want %q", got, tc.want)
			}
		})
	}
}
