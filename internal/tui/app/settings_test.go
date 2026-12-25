// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

type fakeSettingsRuntime struct {
	mu      sync.Mutex
	lastDur time.Duration
	calls   int
}

func (f *fakeSettingsRuntime) SetTaskPollInterval(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDur = d
	f.calls++
}

func (f *fakeSettingsRuntime) snapshot() (time.Duration, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastDur, f.calls
}

func TestSettingsPrefsShowsTaskPollIntervalFromSnapshot(t *testing.T) {
	rt := &fakeSettingsRuntime{}
	s := newSettingsScreen(rt)
	s.SetSnapshot(state.Snapshot{TaskPollIntervalMS: 1500})

	body := s.prefs.view(80)
	if !strings.Contains(stripANSI(body), "Task status poll interval") {
		t.Fatalf("prefs view missing setting label:\n%s", body)
	}
	if !strings.Contains(stripANSI(body), "1.50s") {
		t.Fatalf("prefs view should render the current poll interval (1.50s):\n%s", body)
	}
}

func TestConfigViewMarksUnsetValues(t *testing.T) {
	cfg := newConfigView()
	cfg.setNodes([]state.ConfigNode{{
		Key: "vms",
		Children: []state.ConfigNode{{
			Key: "service_binaries_path", Origin: "unset",
		}},
	}})

	body := stripANSI(cfg.view(100, 10))
	if !strings.Contains(body, "service_binaries_path: (unset)") {
		t.Fatalf("config view should render an explicit unset marker:\n%s", body)
	}
	if !strings.Contains(cfg.view(100, 10), ui.Muted("(unset)")) {
		t.Fatalf("config view should render unset marker with muted styling")
	}
}

func TestSettingsPrefsPlusKeyIncreasesPollIntervalViaRuntime(t *testing.T) {
	rt := &fakeSettingsRuntime{}
	s := newSettingsScreen(rt)
	s.SetSnapshot(state.Snapshot{TaskPollIntervalMS: 1000})

	// Navigate sub-nav cursor onto Preferences, then enter the body.
	keys := []tea.KeyMsg{
		{Type: tea.KeyDown},
		{Type: tea.KeyDown},
		{Type: tea.KeyDown},
		{Type: tea.KeyEnter},
	}
	for _, k := range keys {
		s, _ = s.Update(k)
	}
	// Apply the actual "+" keypress, which the body should consume.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("+")})

	got, calls := rt.snapshot()
	if calls != 1 {
		t.Fatalf("SetTaskPollInterval call count = %d, want 1", calls)
	}
	if got != 1250*time.Millisecond {
		t.Fatalf("SetTaskPollInterval got = %v, want 1.25s", got)
	}
}

func TestSettingsPrefsMinusKeyClampsAtMin(t *testing.T) {
	rt := &fakeSettingsRuntime{}
	s := newSettingsScreen(rt)
	s.SetSnapshot(state.Snapshot{TaskPollIntervalMS: int(state.TaskPollIntervalMin / time.Millisecond)})

	keys := []tea.KeyMsg{
		{Type: tea.KeyDown},
		{Type: tea.KeyDown},
		{Type: tea.KeyDown},
		{Type: tea.KeyEnter},
		{Type: tea.KeyRunes, Runes: []rune("-")},
	}
	for _, k := range keys {
		s, _ = s.Update(k)
	}

	got, _ := rt.snapshot()
	if got != state.TaskPollIntervalMin {
		t.Fatalf("SetTaskPollInterval got = %v, want clamp at %v", got, state.TaskPollIntervalMin)
	}
}

func TestSettingsPrefsZeroResetsToDefault(t *testing.T) {
	rt := &fakeSettingsRuntime{}
	s := newSettingsScreen(rt)
	s.SetSnapshot(state.Snapshot{TaskPollIntervalMS: 5000})

	keys := []tea.KeyMsg{
		{Type: tea.KeyDown},
		{Type: tea.KeyDown},
		{Type: tea.KeyDown},
		{Type: tea.KeyEnter},
		{Type: tea.KeyRunes, Runes: []rune("0")},
	}
	for _, k := range keys {
		s, _ = s.Update(k)
	}

	got, _ := rt.snapshot()
	if got != state.TaskPollIntervalDefault {
		t.Fatalf("SetTaskPollInterval got = %v, want %v", got, state.TaskPollIntervalDefault)
	}
}

func TestSettingsGatewayShowsSetupCommands(t *testing.T) {
	s := newSettingsScreen(nil)
	s.SetSnapshot(state.Snapshot{Router: "running"})
	s.active = subGateway

	body := stripANSI(s.renderBody(96, 18))
	for _, want := range []string{"Gateway", "status: running", "start", "gateway start", "select", "gateway select"} {
		if !strings.Contains(body, want) {
			t.Fatalf("gateway settings body missing %q:\n%s", want, body)
		}
	}
}

func TestSettingsGatewayActionDispatchesCatalogCommand(t *testing.T) {
	m := New(state.NewRuntime())
	m.simpleMode = false
	m.active = 5
	m.settings.active = subGateway
	m.settings.focus = focusBody
	m.settings.gateway.cursor = len(gatewayActions) - 1 // select

	model, _ := m.routeToTab(tea.KeyMsg{Type: tea.KeyEnter})
	got := model.(Model)
	if got.commandID != "cli.gateway.select" {
		t.Fatalf("gateway action commandID = %q, want cli.gateway.select", got.commandID)
	}
}
