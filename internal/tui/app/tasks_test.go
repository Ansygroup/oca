// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

func TestNewTaskFormOnlyShowsEffectiveLiveFields(t *testing.T) {
	form := newTaskForm("sbx-live")
	values := form.Values()

	for _, key := range []string{"sandbox", "prompt"} {
		if _, ok := values[key]; !ok {
			t.Fatalf("new task form missing effective field %q; values=%#v", key, values)
		}
	}
	for _, key := range []string{"planning_route", "general_route", "cua_route", "tools", "timeout", "model", "route"} {
		if _, ok := values[key]; ok {
			t.Fatalf("new task form exposes ignored field %q; values=%#v", key, values)
		}
	}
}

func TestTasksFilterSlashNarrowsTaskList(t *testing.T) {
	screen := newTasksScreen(&fakeTasksRuntime{})
	now := time.Date(2026, 5, 20, 10, 0, 0, 0, time.UTC)
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Tasks: []state.Task{
			{RunID: "run-alpha", SandboxID: "sbx-one", Status: state.TaskDone, CreatedAt: now},
			{RunID: "run-beta", SandboxID: "sbx-two", Status: state.TaskDone, CreatedAt: now},
		},
	})

	var cmd tea.Cmd
	screen, cmd = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if cmd != nil {
		t.Fatalf("filter open returned cmd = %v, want nil", cmd)
	}
	if !screen.CapturesGlobalKeys() {
		t.Fatal("filter mode should capture global keys")
	}

	for _, r := range "beta" {
		screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rows := screen.filteredTasks()
	if len(rows) != 1 || rows[0].RunID != "run-beta" {
		t.Fatalf("filtered tasks = %#v, want run-beta only", rows)
	}
	if screen.CapturesGlobalKeys() {
		t.Fatal("filter mode should stop capturing global keys after Enter")
	}
}

func TestRenderEventKindColorsFailuresAsDanger(t *testing.T) {
	for _, kind := range []string{"task.failed", "task.timeout", "bridge.crash"} {
		if got := eventKindTone(kind); got != ui.ToneDanger {
			t.Fatalf("eventKindTone(%q) = %v, want ToneDanger", kind, got)
		}
	}
}

func TestRenderFullscreenBannerShowsPipelinePhases(t *testing.T) {
	screen := newTasksScreen(&fakeTasksRuntime{})
	task := state.Task{
		RunID:     "run-pipeline",
		SandboxID: "sbx-pipeline",
		Phase:     "executing",
	}

	got := screen.renderFullscreenBanner(120, task)

	for _, want := range []string{"init", "preflight", "executing", "completed"} {
		if !strings.Contains(got, want) {
			t.Fatalf("renderFullscreenBanner() missing %q phase:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"planning", "inference", "terminal"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("renderFullscreenBanner() should drop %q phase:\n%s", unwanted, got)
		}
	}
}

func TestTaskEventRateIsScopedPerRun(t *testing.T) {
	screen := newTasksScreen(&fakeTasksRuntime{})
	screen.IngestBridgeEvent(state.BridgeEvent{RunID: "run-a", EventID: "evt-a1"})
	screen.IngestBridgeEvent(state.BridgeEvent{RunID: "run-a", EventID: "evt-a2"})
	screen.IngestBridgeEvent(state.BridgeEvent{RunID: "run-b", EventID: "evt-b1"})

	if got := screen.runState["run-b"].evtRate; got != 0 {
		t.Fatalf("first event for run-b inherited another run's event rate: %v", got)
	}
}

func TestTaskSessionTitlesAvoidBridgeSessionLabel(t *testing.T) {
	screen := newTasksScreen(&fakeTasksRuntime{})

	got := screen.renderSessionPane(100, 20)

	if strings.Contains(got, "Bridge Session") {
		t.Fatalf("event pane uses ambiguous Bridge Session title:\n%s", got)
	}
	if !strings.Contains(got, "Task Session") {
		t.Fatalf("event pane missing Task Session title:\n%s", got)
	}
}

type fakeTasksRuntime struct{}

func (fakeTasksRuntime) StartTask(state.TaskRunRequest) string { return "run-new" }
func (fakeTasksRuntime) Abort(string)                          {}
func (fakeTasksRuntime) Kill(string)                           {}
func (fakeTasksRuntime) Timeout(string)                        {}
func (fakeTasksRuntime) BridgeEvents(string) <-chan state.BridgeEvent {
	return nil
}
