// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/ui"
)

const (
	// primaryActionCmdID is the sentinel CommandID carried by the pinned
	// primary row; handleSimpleKey intercepts it instead of dispatching.
	primaryActionCmdID = "ui.simple.primary"
	// runTaskCmdID is the single-field task launcher opened by "Run task".
	runTaskCmdID = "ui.task.run"
)

type primaryActionKind int

const (
	primarySetup primaryActionKind = iota
	primaryRun
)

// primaryAction is the resolved next step for the pinned primary row, derived
// purely from the snapshot: full readiness decides between run (ready) and set
// up (not ready). Stopping active tasks lives on dedicated per-task rows.
type primaryAction struct {
	kind primaryActionKind
}

func (m Model) derivePrimaryAction() primaryAction {
	if m.simpleReadinessAllOK() {
		return primaryAction{kind: primaryRun}
	}
	return primaryAction{kind: primarySetup}
}

func (m Model) simpleReadinessAllOK() bool {
	for _, item := range m.simpleReadiness() {
		if !item.ok {
			return false
		}
	}
	return true
}

// simplePrimaryEntry is the accented row 0 of the root navigator. Its tone and
// label track derivePrimaryAction; the dedicated root renderer preserves the
// tone that ui.SimpleList would otherwise flatten.
func (m Model) simplePrimaryEntry() simpleListEntry {
	pa := m.derivePrimaryAction()
	switch pa.kind {
	case primaryRun:
		return simpleListEntry{Label: ui.Accent("▶ Run task"), Detail: "start a task on the active target", CommandID: primaryActionCmdID}
	default:
		return simpleListEntry{Label: ui.Accent("▶ Set up"), Detail: "configure the stack to run a task", CommandID: primaryActionCmdID}
	}
}

// runPrimaryAction performs the state-appropriate flow when Enter lands on the
// primary row: open the setup orchestrator (not ready) or open the Run task
// modal (ready). Stopping a run is handled by the per-task stop rows.
func (m Model) runPrimaryAction() (tea.Model, tea.Cmd) {
	pa := m.derivePrimaryAction()
	switch pa.kind {
	case primaryRun:
		return m.dispatchCatalogCommand(runTaskCmdID)
	default:
		return m.dispatchCatalogCommand(setupOrchestratorCmdID)
	}
}

// renderSimpleRootList renders the root navigator directly rather than via
// ui.SimpleList, whose delegate re-styles each row uniformly and would drop the
// accent/danger tone carried in the pinned primary row. It optionally renders
// the stop-confirm line, then windows the entries to the pane height and marks
// the selected row.
func (m Model) renderSimpleRootList(width, height int) string {
	entries := m.simpleVisibleEntries()
	lines := make([]string, 0, height)
	if m.simpleStopConfirm != "" {
		lines = append(lines, ui.Truncate(ui.Warning("■ Stop "+m.simpleStopConfirm+"?  y / n"), width))
	}
	listH := maxInt(1, height-len(lines))
	start := selectedWindowStart(m.simpleRow, len(entries), listH)
	end := minInt(len(entries), start+listH)
	for i := start; i < end; i++ {
		entry := entries[i]
		marker := "  "
		if i == m.simpleRow {
			marker = ui.Accent("› ")
		}
		line := marker + entry.Label
		if entry.Detail != "" {
			line += "  " + ui.Muted(entry.Detail)
		}
		lines = append(lines, ui.Truncate(line, width))
	}
	return strings.Join(lines, "\n")
}

// handleSimpleStopConfirmKey handles the y/n confirm raised before aborting a
// running task. y/Enter aborts the known run id; n/Esc dismisses; any other key
// is swallowed so the confirm behaves modally.
func (m Model) handleSimpleStopConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	runID := m.simpleStopConfirm
	switch msg.String() {
	case "y", "Y", "enter":
		m.simpleStopConfirm = ""
		if m.runtime == nil {
			return m.toastOnly("task runtime unavailable"), nil
		}
		m.runtime.Abort(runID)
		return m.toastOnly("stopping " + runID), nil
	case "n", "N", "esc":
		m.simpleStopConfirm = ""
		return m.toastOnly("stop canceled"), nil
	default:
		return m, nil
	}
}
