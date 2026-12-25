// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/ui"
)

const (
	setupOrchestratorCmdID = "ui.setup.orchestrator"
	setupRunAllCmdID       = "ui.setup.runall"

	setupStageRouter  = "router"
	setupStageGateway = "gateway"
	setupStageTarget  = "target"

	setupStatusError = "error"

	// setupWaitTimeoutFrames bounds how long run-all waits for an async stage
	// (e.g. router) before stopping. 150 ticks at the 200ms TickMsg ≈ 30s.
	setupWaitTimeoutFrames = 150
)

// setupStage is one row of the setup checklist, projected from the readiness
// items. It is a pure view; no state is persisted.
type setupStage struct {
	id     string
	label  string
	status string
	detail string
	action string
}

// setupStages collapses the readiness items into the actionable
// stages and resolves each one's status. The first non-done, non-error stage is
// current; an error detail wins over current/pending for that stage.
func (m Model) setupStages() []setupStage {
	routerReady, routerDetail := m.simpleReadyRouterService()
	providerReady, providerDetail := m.simpleReadyProvider()
	gatewayReady, gatewayDetail := m.simpleReadyGateway()
	targetDetail, targetReady := m.simpleReadyTarget()
	router := simpleReadyItem{label: "router", ok: routerReady, detail: routerDetail}
	provider := simpleReadyItem{label: "provider", ok: providerReady, detail: providerDetail}
	route := simpleReadyItem{label: "route", ok: len(m.snap.Routes) > 0, detail: fmt.Sprintf("%d configured", len(m.snap.Routes))}
	gateway := simpleReadyItem{label: "gateway", ok: gatewayReady, detail: gatewayDetail}
	target := simpleReadyItem{label: "target", ok: targetReady, detail: targetDetail}

	// Stage order mirrors the readiness pill (gateway · router · target): the
	// gateway comes up first, then the router, then a target is created.
	//
	// The router stage owns the whole router: the process must be running AND
	// it must be configured with at least one provider and route. Its launch
	// action is therefore two-phase — start the process while it is down, then
	// open the Router Setup wizard to configure provider + route.
	stages := []setupStage{
		{id: setupStageGateway, label: "gateway", detail: gateway.detail, action: "cli.gateway.start"},
		{id: setupStageRouter, label: "router", detail: routerStageDetail(router, provider, route), action: routerStageAction(router)},
		{id: setupStageTarget, label: "target", detail: target.detail, action: "target.create"},
	}
	done := []bool{gateway.ok, router.ok && provider.ok && route.ok, target.ok}
	errored := []bool{
		false,
		strings.Contains(strings.ToLower(provider.detail), "missing"),
		stageHasError(target.detail),
	}

	firstUnfinished := -1
	for i := range stages {
		if !done[i] {
			firstUnfinished = i
			break
		}
	}
	for i := range stages {
		switch {
		case done[i]:
			stages[i].status = checkpointDone
		case errored[i]:
			stages[i].status = setupStatusError
		case i == firstUnfinished:
			stages[i].status = checkpointCurrent
		default:
			stages[i].status = checkpointPending
		}
	}
	return stages
}

// routerStageDetail describes the merged router stage with one labelled facet
// per underlying readiness item — service (the process), provider, and route —
// so the row reads "service(running :8090) · provider(1 configured) ·
// route(3 configured)". While the process is down the provider/route facets are
// moot, so only the service facet is shown.
func routerStageDetail(router, provider, route simpleReadyItem) string {
	if !router.ok {
		return fmt.Sprintf("service(%s)", router.detail)
	}
	return fmt.Sprintf("service(%s) · provider(%s) · route(%s)", router.detail, provider.detail, route.detail)
}

// routerStageAction resolves the merged router stage's launch action from the
// process state: start the daemon while it is down, otherwise open the Router
// Setup wizard to configure the provider + route.
func routerStageAction(router simpleReadyItem) string {
	if !router.ok {
		return "cli.router.start"
	}
	return routerSetupWizardCmdID
}

// stageHasError reports whether a readiness detail signals a failure the
// sequencer must stop on. The target detail emits "failed" or "down".
func stageHasError(detail string) bool {
	d := strings.ToLower(detail)
	return strings.Contains(d, "failed") || strings.Contains(d, "down")
}

func (m Model) setupStageLabel(id string) string {
	for _, s := range m.setupStages() {
		if s.id == id {
			return s.label
		}
	}
	return id
}

func (m Model) setupStageDone(id string) bool {
	for _, s := range m.setupStages() {
		if s.id == id {
			return s.status == checkpointDone
		}
	}
	return false
}

// startSetupRunAll arms the sequencer and kicks the first unfinished stage.
func (m Model) startSetupRunAll() (Model, tea.Cmd) {
	m.setupRunAll = true
	m.setupWaitStageID = ""
	m.setupWaitAction = ""
	m.setupWaitFrames = 0
	return m.advanceSetup()
}

// advanceSetup is the snapshot-driven run-all state machine: stop on the first
// errored stage, complete when all stages are done, else launch the first
// unfinished stage (without relaunching the one already being waited on).
func (m Model) advanceSetup() (Model, tea.Cmd) {
	if !m.setupRunAll {
		return m, nil
	}
	stages := m.setupStages()
	for _, s := range stages {
		if s.status == setupStatusError {
			return m.stopSetupRunAll("setup stopped: " + s.label + " · " + s.detail), nil
		}
	}
	var next *setupStage
	for i := range stages {
		if stages[i].status != checkpointDone {
			next = &stages[i]
			break
		}
	}
	if next == nil {
		return m.stopSetupRunAll("setup complete"), nil
	}
	// Guard on the resolved action, not just the stage id, so the two-phase
	// router stage relaunches when its action flips from cli.router.start to
	// the Router Setup wizard once the process comes up.
	if m.setupWaitStageID == next.id && m.setupWaitAction == next.action {
		return m, nil
	}
	m.setupWaitStageID = next.id
	m.setupWaitAction = next.action
	m.setupWaitFrames = 0
	model, cmd := m.dispatchCatalogCommand(next.action)
	return model.(Model), cmd
}

func (m Model) stopSetupRunAll(toast string) Model {
	m.setupRunAll = false
	m.setupWaitStageID = ""
	m.setupWaitAction = ""
	m.setupWaitFrames = 0
	m.toast = toast
	m.toastTS = time.Now()
	return m
}

// simplePathIsSetup reports whether the Config pane is showing the setup
// orchestrator checklist (path == ["setup wizard"]).
func (m Model) simplePathIsSetup() bool {
	return len(m.simplePath) == 1 && m.simplePath[0] == "setup wizard"
}

// simpleSetupEntries builds the checklist rows: a back affordance, the
// "Run all" row, then one row per stage. Stage labels are pre-styled with their
// status glyph; the dedicated renderer adds the selection marker and detail.
// Each stage row carries its launch action in CommandID.
func (m Model) simpleSetupEntries() []simpleListEntry {
	entries := []simpleListEntry{
		{Label: "..", IsBack: true},
		{Label: ui.Accent("▸ Run all"), Detail: "setup everything unfinished", CommandID: setupRunAllCmdID},
	}
	for _, stage := range m.setupStages() {
		entries = append(entries, simpleListEntry{
			Label:     setupStageGlyphLabel(stage),
			Detail:    stage.detail,
			CommandID: stage.action,
		})
	}
	return entries
}

// renderSimpleSetupChecklist renders the setup checklist directly rather than
// via ui.SimpleList, whose delegate re-styles each row uniformly and would drop
// the per-glyph status tones carried in entry.Label. It windows simpleSetupEntries
// to the pane height and marks the selected row.
func (m Model) renderSimpleSetupChecklist(width, height int) string {
	entries := m.simpleSetupEntries()
	start := selectedWindowStart(m.simpleRow, len(entries), height)
	end := minInt(len(entries), start+height)
	lines := make([]string, 0, end-start)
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

// setupStageGlyphLabel renders a stage's status glyph + label in the matching
// tone, mirroring renderSimpleCheckpoint's glyph language.
func setupStageGlyphLabel(stage setupStage) string {
	switch stage.status {
	case checkpointDone:
		return ui.Success("● " + stage.label)
	case checkpointCurrent:
		return ui.Warning("◐ " + stage.label)
	case setupStatusError:
		return ui.Danger("✕ " + stage.label)
	default:
		return ui.StatusMuted("○ " + stage.label)
	}
}
