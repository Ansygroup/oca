// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

// nodeStatus is the resolved visual health of a sandbox or VM node.
type nodeStatus int

const (
	statusIdle nodeStatus = iota
	statusWorking
	statusReady
	statusFailed
	statusDestroying
)

// linkKind is the resolved visual state of a sandbox↔VM binding.
type linkKind int

const (
	linkNone linkKind = iota
	linkPending
	linkActive
	linkError
)

func sandboxStatus(s state.SandboxState) nodeStatus {
	switch s {
	case state.SandboxProvisioning, state.SandboxPulling, state.SandboxBootstrapping:
		return statusWorking
	case state.SandboxReady:
		return statusReady
	case state.SandboxFailed:
		return statusFailed
	case state.SandboxDestroying:
		return statusDestroying
	default:
		return statusIdle
	}
}

func vmStatus(ssh state.SSHState, agent state.AgentState) nodeStatus {
	switch {
	case ssh == state.SSHDown || agent == state.AgentFailed:
		return statusFailed
	case ssh == state.SSHUp && agent == state.AgentInstalled:
		return statusReady
	case ssh == state.SSHTesting || agent == state.AgentInstalling || agent == state.AgentRemoving:
		return statusWorking
	default:
		return statusIdle
	}
}

// bindingLinkKind resolves a set of binding status strings (from
// bindingRolesAndStatuses) into a single link visual. Precedence is
// error > pending > active, independent of input order.
func bindingLinkKind(statuses []string) linkKind {
	if len(statuses) == 0 {
		return linkNone
	}
	var hasError, hasPending, hasActive bool
	for _, s := range statuses {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case string(state.BindingError):
			hasError = true
		case string(state.BindingPending):
			hasPending = true
		case string(state.BindingActive):
			hasActive = true
		}
	}
	switch {
	case hasError:
		return linkError
	case hasPending:
		return linkPending
	case hasActive:
		return linkActive
	default:
		return linkPending
	}
}

// glyph is a single rendered cell: a raw character plus its color tone.
type glyph struct {
	ch   string
	tone ui.Tone
}

func (g glyph) styled() string { return ui.Text(g.ch, g.tone) }

var workingCycle = []string{"◐", "◓", "◑", "◒"}
var busyCycle = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func workingSpinner(frame int) string { return workingCycle[frame%len(workingCycle)] }
func busySpinner(frame int) string    { return busyCycle[frame%len(busyCycle)] }

func statusGlyph(st nodeStatus, frame int) glyph {
	switch st {
	case statusReady:
		return glyph{"●", ui.ToneSuccess}
	case statusFailed:
		return glyph{"✕", ui.ToneDanger}
	case statusDestroying:
		return glyph{"◍", ui.ToneWarning}
	case statusWorking:
		return glyph{workingSpinner(frame), ui.ToneWarning}
	default:
		return glyph{"◌", ui.ToneStatusMuted}
	}
}

// packetIndex returns the 0-based position of a travelling packet along a
// connector of the given length for the current frame. Returns 0 for a
// zero-length connector.
func packetIndex(frame, length int) int {
	if length <= 0 {
		return 0
	}
	return frame % length
}

// pairLinkKind resolves the binding visual for a pair from the snapshot's
// binding statuses.
func (m Model) pairLinkKind(pair targetPair) linkKind {
	_, statuses := m.bindingRolesAndStatuses(pair.SandboxID, pair.VMID)
	return bindingLinkKind(statuses)
}

// pairActiveTask returns the first in-flight task for the pair's sandbox, or
// nil when none is active.
func (m Model) pairActiveTask(pair targetPair) *state.Task {
	for i := range m.snap.Tasks {
		task := &m.snap.Tasks[i]
		if task.SandboxID != pair.SandboxID {
			continue
		}
		switch task.Status {
		case state.TaskQueued, state.TaskRunning, state.TaskPlanning, state.TaskExecuting:
			return task
		}
	}
	return nil
}

// pipelineLinkWidth is the fixed display width of the link segment so the VM
// column lines up across rows.
const pipelineLinkWidth = 6

// pipelineLink renders the sandbox→vm link as a left→right arrow, colored by
// link state: active (success), pending (warning), error ("═✕▶", danger), or
// unlinked ("┄┄┄▶", muted). While a task is in flight a packet glyph travels
// along the arrow toward the VM. Roles are not encoded here — the focused row
// spells them out in full, which doubles as the legend.
func (m Model) pipelineLink(pair targetPair, frame int) string {
	switch m.pairLinkKind(pair) {
	case linkError:
		return ui.Danger("═✕▶")
	case linkNone:
		return ui.StatusMuted("┄┄┄▶")
	}

	fill, tone := "═", ui.ToneSuccess
	if m.pairLinkKind(pair) == linkPending {
		fill, tone = "┄", ui.ToneWarning
	}

	arrow := []rune(strings.Repeat(fill, 4))
	if m.pairActiveTask(pair) != nil {
		arrow[packetIndex(frame, len(arrow))] = []rune(busySpinner(frame))[0]
	}
	return ui.Text(string(arrow)+"▶", tone)
}

// circledDigits and circledIndex render small target ordinals (①②…).
var circledDigits = []rune("⓪①②③④⑤⑥⑦⑧⑨")

func circledIndex(n int) string {
	if n >= 0 && n < len(circledDigits) {
		return string(circledDigits[n])
	}
	return fmt.Sprintf("%d", n)
}

// padTo right-pads a (possibly styled) string with spaces to a display width.
func padTo(s string, w int) string {
	if d := w - ui.Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// pairStatusLabel returns the styled status word for a pair (without a glyph),
// reusing pairRosterStatus's task-aware resolution. The node glyphs already
// convey per-node health, so only the word is used here.
func (m Model) pairStatusLabel(pair targetPair, frame int) string {
	_, label := m.pairRosterStatus(pair, frame)
	return label
}

// pairRosterStatus resolves the compact status cell (styled glyph, styled
// label) for a target. An active task takes priority over node health, so a
// running/queued task is always visible; otherwise the pair's VM/sandbox
// readiness drives the label.
func (m Model) pairRosterStatus(pair targetPair, frame int) (string, string) {
	if task := m.pairActiveTask(pair); task != nil {
		if task.Status == state.TaskQueued {
			return ui.StatusMuted("◌"), ui.StatusMuted("queued")
		}
		return ui.Accent(busySpinner(frame)), ui.Muted("run")
	}
	vmSt := vmStatus(m.vmSSHState(pair.VMID), m.vmAgentState(pair.VMID))
	sbxSt := sandboxStatus(m.sandboxState(pair.SandboxID))
	switch {
	case m.vmSSHState(pair.VMID) == state.SSHDown:
		return ui.Danger("✕"), ui.Danger("ssh down")
	case vmSt == statusFailed || sbxSt == statusFailed:
		return ui.Danger("✕"), ui.Danger("failed")
	case sbxSt == statusDestroying:
		return ui.Warning("◍"), ui.Warning("destroying")
	case vmSt == statusWorking || sbxSt == statusWorking:
		return ui.Warning(workingSpinner(frame)), ui.Muted("setup")
	case vmSt == statusReady && sbxSt == statusReady:
		return ui.Success("●"), ui.Muted("idle")
	default:
		return ui.StatusMuted("◌"), ui.StatusMuted("idle")
	}
}

// moveRosterSelection advances the active target pair by delta positions
// (wrapping) when the topology pane is focused. It writes the shared
// active-target selection directly (no toast) so held-key navigation stays
// quiet; the ▸ marker and progress strip provide the feedback.
func (m Model) moveRosterSelection(delta int) Model {
	pairs := m.targetPairs()
	if len(pairs) == 0 {
		return m
	}
	idx := m.targetPairIndex(m.selectedTargetPair())
	if idx < 0 {
		idx = 0
	}
	next := ((idx+delta)%len(pairs) + len(pairs)) % len(pairs)
	m.activeTargetSbx = pairs[next].SandboxID
	m.activeTargetVM = pairs[next].VMID
	return m
}

// renderTargetPipelineRow renders one target as a horizontal pipeline:
//
//	▸① sbx-1 ●  ════▶  vm-1 ● idle
//
// The sandbox is the agent host (the noca agent runs inside it), so it is
// the left node; the link arrow points at the VM (the target). On the focused
// row the active roles are spelled out after the status label.
func (m Model) renderTargetPipelineRow(num int, pair targetPair, focused bool, maxSbx, maxVM, width int) string {
	frame := m.simpleAnimFrame
	marker := "  "
	if focused {
		marker = ui.Accent("▸ ")
	}
	sbxGlyph := statusGlyph(sandboxStatus(m.sandboxState(pair.SandboxID)), frame).styled()
	vmGlyph := statusGlyph(vmStatus(m.vmSSHState(pair.VMID), m.vmAgentState(pair.VMID)), frame).styled()

	line := marker + circledIndex(num) + " " +
		padTo(m.sandboxName(pair.SandboxID), maxSbx) + " " + sbxGlyph + " " +
		ui.Muted(m.sandboxInterface(pair.SandboxID)) + "  " +
		padTo(m.pipelineLink(pair, frame), pipelineLinkWidth) + "  " +
		padTo(m.vmName(pair.VMID), maxVM) + " " + vmGlyph + " " +
		m.pairStatusLabel(pair, frame)

	// The focused row spells the active roles out in full (terminal/browser/
	// computer); other rows omit role detail to stay compact.
	if focused && m.pairLinkKind(pair) == linkActive {
		if roles, _ := m.bindingRolesAndStatuses(pair.SandboxID, pair.VMID); len(roles) > 0 {
			line += ui.Muted(" · " + strings.Join(roles, "·"))
		}
	}
	return ui.Truncate(line, width)
}

// highlightRow renders a row as a full-width selection bar: the per-segment
// colors are stripped and the whole (width-padded) line is repainted in the
// low-contrast highlight wash (dark NVIDIA-green tint), reading as a translucent
// overlay rather than a glaring solid bar. This keeps every row exactly one line
// tall, so moving the selection never shifts the other rows up or down.
func highlightRow(content string, width int) string {
	plain := padTo(ansi.Strip(content), width)
	return ui.Highlight(plain)
}

// renderTargetPipeline lays out one pipeline row per target, windowed to the
// available height around the focused row with a "… +N" overflow marker. Every
// row is a single line; the selected row is repainted as a full-width highlight
// bar (no extra lines), so the list stays put as the selection moves. The
// sandbox and VM name columns are aligned across the visible rows.
func (m Model) renderTargetPipeline(pairs []targetPair, focused targetPair, width, height int) string {
	focusIdx, found := 0, false
	for i, p := range pairs {
		if p.SandboxID == focused.SandboxID && p.VMID == focused.VMID {
			focusIdx, found = i, true
			break
		}
	}

	rowsAvail := maxInt(1, height)
	// Reserve a row for the +N overflow marker when not everything fits.
	if len(pairs) > rowsAvail {
		rowsAvail = maxInt(1, rowsAvail-1)
	}
	start := selectedWindowStart(focusIdx, len(pairs), rowsAvail)
	end := minInt(len(pairs), start+rowsAvail)

	var maxSbx, maxVM int
	for i := start; i < end; i++ {
		maxSbx = maxInt(maxSbx, ui.Width(m.sandboxName(pairs[i].SandboxID)))
		maxVM = maxInt(maxVM, ui.Width(m.vmName(pairs[i].VMID)))
	}

	lines := make([]string, 0, end-start+1)
	for i := start; i < end; i++ {
		sel := found && i == focusIdx
		row := m.renderTargetPipelineRow(i+1, pairs[i], sel, maxSbx, maxVM, width)
		if sel {
			row = highlightRow(row, width)
		}
		lines = append(lines, row)
	}
	if end < len(pairs) {
		lines = append(lines, ui.Muted(fmt.Sprintf("  … +%d", len(pairs)-end)))
	}
	return strings.Join(lines, "\n")
}

// renderSimpleTargets builds the "Targets" panel: one horizontal pipeline row
// per target (sandbox → roles → VM), or a muted hint when there are none.
func (m Model) renderSimpleTargets(width, height int) string {
	focused := m.simpleFocus == simpleSectionReserved
	pairs := m.targetPairs()
	sel := m.selectedTargetPair()
	inner := ui.PanelInnerWidth(width)
	bodyH := maxInt(1, height-3)

	body := ui.Muted("(no targets)")
	title := "Targets"
	if len(pairs) > 0 {
		body = m.renderTargetPipeline(pairs, sel, inner, bodyH)
		title = fmt.Sprintf("Targets (%d)", len(pairs))
	}

	return ui.Panel{
		Title:   title,
		Body:    body,
		Width:   width,
		Height:  height,
		Focused: focused,
	}.View()
}
