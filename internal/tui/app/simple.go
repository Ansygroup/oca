// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

// simpleNode describes one entry in the static noca command tree used by
// simple mode's drill-down navigator. A node is either a group (Children
// non-empty, CommandID empty) or a leaf (CommandID non-empty, Children nil).
type simpleNode struct {
	Label     string
	CommandID string
	Children  []simpleNode
}

// simpleListEntry is a single visible row at the current navigation level. A
// row is either the synthetic ".." back affordance, a group, or a leaf.
type simpleListEntry struct {
	Label     string
	Detail    string
	CommandID string
	IsGroup   bool
	IsBack    bool
	IsTarget  bool
	SandboxID string
	VMID      string
	StopRunID string
}

type simpleSection int

const (
	simpleSectionConfig simpleSection = iota
	simpleSectionReserved
	simpleSectionLog
)

func (m Model) handleSimpleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	switch msg.String() {
	case "tab":
		m.simpleFocus = (m.simpleFocus + 1) % 3
		return m, nil, true
	case "shift+tab":
		m.simpleFocus = (m.simpleFocus + 2) % 3
		return m, nil, true
	case "up", "k":
		return m.moveSimpleSelection(-1), nil, true
	case "down", "j":
		return m.moveSimpleSelection(1), nil, true
	case "left", "h", "esc", "backspace":
		return m.navigateSimpleBack(), nil, true
	case "c":
		return m.handleSimpleTargetCreate()
	case "e":
		return m.handleSimpleTargetCommand("target.edit")
	case "d":
		return m.handleSimpleTargetCommand("target.destroy")
	case "a":
		if m.simplePathIsSetup() {
			model, cmd := m.startSetupRunAll()
			return model, cmd, true
		}
		return m, nil, false
	case "right", "l", "enter":
		return m.activateSimpleEntry()
	default:
		return m, nil, false
	}
}

func (m Model) moveSimpleSelection(delta int) Model {
	if m.simpleFocus == simpleSectionReserved {
		return m.moveRosterSelection(delta)
	}
	if m.simpleFocus != simpleSectionConfig {
		return m
	}
	if entries := m.simpleVisibleEntries(); len(entries) > 0 {
		m.simpleRow = (m.simpleRow + delta + len(entries)) % len(entries)
	}
	return m
}

func (m Model) navigateSimpleBack() Model {
	if m.simpleFocus != simpleSectionConfig {
		m.simpleFocus = simpleSectionConfig
		return m
	}
	m.simplePopPath()
	return m
}

func (m Model) handleSimpleTargetCreate() (tea.Model, tea.Cmd, bool) {
	if !m.simplePathIsTargetSelect() {
		return m, nil, false
	}
	model, cmd := m.dispatchCatalogCommand("target.create")
	return model, cmd, true
}

func (m Model) handleSimpleTargetCommand(command string) (tea.Model, tea.Cmd, bool) {
	if !m.simplePathIsTargetSelect() {
		return m, nil, false
	}
	entry, ok := m.simpleSelectedEntry()
	if !ok || !entry.IsTarget {
		return m.toastOnly("select a target first"), nil, true
	}
	m = m.selectTarget(entry.SandboxID, entry.VMID)
	model, cmd := m.dispatchCatalogCommand(command)
	return model, cmd, true
}

func (m Model) activateSimpleEntry() (tea.Model, tea.Cmd, bool) {
	entry, ok := m.simpleSelectedEntry()
	if !ok {
		return m, nil, true
	}
	if entry.IsBack {
		m.simplePopPath()
		return m, nil, true
	}
	if m.simplePathIsSetup() && entry.CommandID == setupRunAllCmdID {
		model, cmd := m.startSetupRunAll()
		return model, cmd, true
	}
	return m.activateSimpleAction(entry)
}

func (m Model) activateSimpleAction(entry simpleListEntry) (tea.Model, tea.Cmd, bool) {
	if entry.IsGroup {
		m.simplePushPath(entry.Label)
		return m, nil, true
	}
	if entry.IsTarget {
		return m.selectTarget(entry.SandboxID, entry.VMID), nil, true
	}
	if entry.StopRunID != "" {
		m.simpleStopConfirm = entry.StopRunID
		return m, nil, true
	}
	if entry.CommandID == primaryActionCmdID {
		model, cmd := m.runPrimaryAction()
		return model, cmd, true
	}
	if entry.CommandID == "" {
		return m, nil, true
	}
	model, cmd := m.dispatchCatalogCommand(entry.CommandID)
	return model, cmd, true
}

func (m Model) simpleShortHelp() []ui.KeyHint {
	hints := []ui.KeyHint{
		ui.Hint("Tab", "section"),
	}
	switch m.simpleFocus {
	case simpleSectionLog:
		hints = append(hints,
			ui.Hint("↑↓", "logs"),
			ui.Hint("⇧←/⇧→", "scroll"),
			ui.Hint("End", "follow"),
		)
	case simpleSectionReserved:
		hints = append(hints,
			ui.Hint("↑↓", "target"),
			ui.Hint("esc", "config"),
		)
	default:
		hints = append(hints,
			ui.Hint("↑↓", "config"),
			ui.Hint("⏎", "open"),
		)
	}
	if m.simpleFocus == simpleSectionConfig && m.simplePathIsTargetSelect() {
		hints = []ui.KeyHint{
			ui.Hint("Tab", "section"),
			ui.Hint("↑↓", "target"),
			ui.Hint("⏎", "select"),
			ui.Hint("c", "create"),
			ui.Hint("e", "edit"),
			ui.Hint("d", "destroy"),
		}
	}
	if m.simpleFocus == simpleSectionConfig && m.simplePathIsSetup() {
		hints = []ui.KeyHint{
			ui.Hint("Tab", "section"),
			ui.Hint("↑↓", "stage"),
			ui.Hint("⏎", "run"),
			ui.Hint("a", "run all"),
		}
	}
	if m.simpleFocus == simpleSectionConfig && m.simpleStopConfirm != "" {
		return []ui.KeyHint{
			ui.Hint("Tab", "section"),
			ui.Hint("y", "stop"),
			ui.Hint("n", "cancel"),
		}
	}
	if len(m.simplePath) > 0 {
		hints = append(hints, ui.Hint("esc", "back"))
	}
	hints = append(hints,
		ui.Hint("^K", "commands"),
	)
	return hints
}

func (m Model) renderSimple(width, height int) string {
	if height < 8 {
		return ""
	}
	rows := ui.SplitRows(height, ui.Track{Frac: 0.10, Min: 4}, ui.Track{Frac: 0.60, Min: 10}, ui.Track{Frac: 0.30, Min: 5})
	progress := m.renderSimpleProgress(width, rows[0])
	body := m.renderSimpleBody(width, rows[1])
	logs := m.renderSimpleLogs(width, rows[2])
	return ui.Stack(progress, body, logs)
}

func (m Model) renderSimpleProgress(width, height int) string {
	title, done, total, detail := m.simpleProgress()
	inner := ui.PanelInnerWidth(width)
	checkpoints := m.simpleProgressCheckpoints()
	showCount := title != "Readiness"
	body := strings.Join([]string{
		simpleCheckpointLine(title, done, total, checkpoints, inner, showCount),
		ui.Muted(detail),
	}, "\n")
	return ui.Panel{
		Body:   body,
		Width:  width,
		Height: height,
	}.View()
}

func (m Model) renderSimpleBody(width, height int) string {
	if width < 92 {
		configH := maxInt(5, height/2)
		editH := maxInt(4, height-configH)
		return ui.Stack(
			m.renderSimpleConfig(width, configH),
			m.renderSimpleSelected(width, editH),
		)
	}
	cols := ui.SplitColumns(width, ui.Track{Frac: 0.52, Min: 42}, ui.Track{Frac: 0.48, Min: 36})
	return ui.Columns{
		Panes: []ui.Pane{
			{Content: m.renderSimpleConfig(cols[0], height), Width: cols[0]},
			{Content: m.renderSimpleSelected(cols[1], height), Width: cols[1]},
		},
		Width:      width,
		Gap:        1,
		StackBelow: 92,
	}.View()
}

func (m Model) renderSimpleConfig(width, height int) string {
	bodyH := maxInt(1, height-3)
	title := "Config"
	if path := m.simplePathLabel(); path != "" {
		title = "Config · " + path
	}
	var body string
	if m.simplePathIsSetup() {
		body = m.renderSimpleSetupChecklist(ui.PanelInnerWidth(width), bodyH)
	} else if len(m.simplePath) == 0 {
		body = m.renderSimpleRootList(ui.PanelInnerWidth(width), bodyH)
	} else {
		entries := m.simpleVisibleEntries()
		start := selectedWindowStart(m.simpleRow, len(entries), bodyH)
		end := minInt(len(entries), start+bodyH)
		listItems := make([]ui.SimpleListItem, 0, end-start)
		for i := start; i < end; i++ {
			entry := entries[i]
			listItems = append(listItems, ui.SimpleListItem{
				Label:  entry.Label,
				Detail: entry.Detail,
			})
		}
		body = ui.SimpleList{Items: listItems, Selected: m.simpleRow - start, Width: ui.PanelInnerWidth(width), Height: bodyH}.View()
	}
	return ui.Panel{
		Title:   title,
		Body:    body,
		Width:   width,
		Height:  height,
		Focused: m.simpleFocus == simpleSectionConfig,
	}.View()
}

func (m Model) renderSimpleSelected(width, height int) string {
	return m.renderSimpleTargets(width, height)
}

func (m Model) renderSimpleLogs(width, height int) string {
	body := m.simpleLogVP.View()
	if !m.simpleLogReady || len(m.snap.Logs) == 0 {
		body = ui.Muted("no recent activity yet")
	}
	title := "Log"
	if !m.simpleLogFollow {
		title += "  " + ui.Muted("(scrolled · End follow)")
	}
	return ui.Panel{
		Title:   title,
		Body:    body,
		Width:   width,
		Height:  height,
		Focused: m.simpleFocus == simpleSectionLog,
	}.View()
}

// simpleLogContentWidth chooses the viewport's logical line width. We use a
// generous fixed value (independent of frame width) so long log lines can
// scroll horizontally instead of wrapping.
const simpleLogContentWidth = 400

// simpleLogPanelHeight derives the simple-mode log panel height from the
// outer body height using the same SplitRows ratios as renderSimple. Kept in
// one place so the row split stays in sync with the viewport sizing.
func (m Model) simpleLogPanelHeight(bodyH int) int {
	rows := ui.SplitRows(bodyH, ui.Track{Frac: 0.10, Min: 4}, ui.Track{Frac: 0.60, Min: 10}, ui.Track{Frac: 0.30, Min: 5})
	return rows[2]
}

// resizeSimpleLogVP updates the persistent viewport's pixel dimensions to the
// current frame, preserving the user's scroll position. Called from the
// WindowSizeMsg branch in app.go.
func (m *Model) resizeSimpleLogVP() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	logH := m.simpleLogPanelHeight(m.bodyHeight())
	contentH := maxInt(1, logH-3)
	innerW := ui.PanelInnerWidth(m.width)
	if !m.simpleLogReady {
		m.simpleLogVP = viewport.New(innerW, contentH)
		m.simpleLogVP.SetHorizontalStep(8)
		m.simpleLogReady = true
	} else {
		m.simpleLogVP.Width = innerW
		m.simpleLogVP.Height = contentH
	}
}

// refreshSimpleLogContent rebuilds the viewport's content from m.snap.Logs.
// When following the tail, scroll position is reset to the bottom so newest
// lines stay visible. When the user has manually scrolled up (followed=false)
// the position is preserved unchanged.
func (m *Model) refreshSimpleLogContent() {
	if !m.simpleLogReady {
		m.resizeSimpleLogVP()
	}
	if !m.simpleLogReady {
		return
	}
	var b strings.Builder
	for i, line := range m.snap.Logs {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(formatLowerLogLine(line, simpleLogContentWidth))
	}
	m.simpleLogVP.SetContent(b.String())
	if m.simpleLogFollow {
		m.simpleLogVP.GotoBottom()
	}
}

// handleSimpleLogScrollKey routes scroll keypresses to the persistent log
// viewport. Returns true if the key was consumed so the caller skips the
// Config navigator. PgUp/PgDn page vertically, Shift+arrows scroll
// horizontally by viewport.HorizontalStep cells, Home jumps to the top
// (disables follow), End jumps to the bottom and re-enables follow.
func (m *Model) handleSimpleLogScrollKey(msg tea.KeyMsg) bool {
	if !m.simpleLogReady || m.simpleFocus != simpleSectionLog {
		return false
	}
	switch msg.String() {
	case "up", "k":
		m.simpleLogVP.ScrollUp(1)
		m.simpleLogFollow = m.simpleLogVP.AtBottom()
		return true
	case "down", "j":
		m.simpleLogVP.ScrollDown(1)
		m.simpleLogFollow = m.simpleLogVP.AtBottom()
		return true
	case "pgup":
		m.simpleLogVP.HalfPageUp()
		m.simpleLogFollow = m.simpleLogVP.AtBottom()
		return true
	case "pgdown":
		m.simpleLogVP.HalfPageDown()
		m.simpleLogFollow = m.simpleLogVP.AtBottom()
		return true
	case "home":
		m.simpleLogVP.GotoTop()
		m.simpleLogFollow = false
		return true
	case "end":
		m.simpleLogVP.GotoBottom()
		m.simpleLogFollow = true
		return true
	case "shift+left":
		m.simpleLogVP.ScrollLeft(8)
		return true
	case "shift+right":
		m.simpleLogVP.ScrollRight(8)
		return true
	}
	return false
}

// simpleCommandTree returns the static noca command tree used by simple
// mode. Leaves whose CommandID is not present in the catalog are dropped so
// the navigator never shows unmapped rows.
func simpleCommandTree() []simpleNode {
	providerCommands := []simpleNode{
		{Label: "create", CommandID: "cli.router.provider.create"},
		{Label: "list", CommandID: "cli.router.provider.list"},
		{Label: "update", CommandID: "cli.router.provider.update"},
		{Label: "delete", CommandID: "cli.router.provider.delete"},
		{Label: "test", CommandID: "cli.router.provider.test"},
	}
	raw := []simpleNode{
		{Label: "setup wizard", CommandID: setupOrchestratorCmdID},
		{Label: "manage", Children: []simpleNode{
			{Label: "gateway", Children: []simpleNode{
				{Label: "start", CommandID: "cli.gateway.start"},
				{Label: "status", CommandID: "cli.gateway.status"},
				{Label: "stop", CommandID: "cli.gateway.stop"},
				{Label: "destroy", CommandID: "cli.gateway.destroy"},
				{Label: "info", CommandID: "cli.gateway.info"},
				{Label: "select", CommandID: "cli.gateway.select"},
			}},
			{Label: "target", Children: []simpleNode{
				// Selecting a target is handled by the Targets pane (focus it,
				// then ↑/↓), so no redundant "select" entry here.
				{Label: "create", CommandID: "target.create"},
				{Label: "destroy", CommandID: "target.destroy"},
				{Label: "edit", CommandID: "target.edit"},
			}},
			{Label: "router", Children: []simpleNode{
				{Label: "setup wizard", CommandID: routerSetupWizardCmdID},
				{Label: "manage", Children: []simpleNode{
					{Label: "start", CommandID: "cli.router.start"},
					{Label: "status", CommandID: "cli.router.status"},
					{Label: "stop", CommandID: "cli.router.stop"},
					{Label: "restart", CommandID: "cli.router.restart"},
					{Label: "probe", CommandID: "cli.router.probe"},
					{Label: "provider", Children: providerCommands},
					{Label: "route", Children: []simpleNode{
						{Label: "add", CommandID: "cli.router.route.add"},
						{Label: "list", CommandID: "cli.router.route.list"},
						{Label: "update", CommandID: "cli.router.route.update"},
						{Label: "remove", CommandID: "cli.router.route.remove"},
						{Label: "test", CommandID: "cli.router.route.test"},
					}},
				}},
			}},
			{Label: "task", Children: []simpleNode{
				{Label: "list", CommandID: "cli.task.list"},
				{Label: "start", CommandID: "cli.task.start"},
				{Label: "stop", CommandID: "cli.task.stop"},
				{Label: "status", CommandID: "cli.task.status"},
				{Label: "logs", CommandID: "cli.task.logs"},
				{Label: "destroy", CommandID: "cli.task.destroy"},
			}},
		}},
	}
	return pruneSimpleNodes(raw)
}

// pruneSimpleNodes drops leaves whose CommandID is missing from the catalog
// and groups whose children all got pruned. Order is preserved.
func pruneSimpleNodes(nodes []simpleNode) []simpleNode {
	out := make([]simpleNode, 0, len(nodes))
	for _, node := range nodes {
		if len(node.Children) > 0 {
			pruned := pruneSimpleNodes(node.Children)
			if len(pruned) == 0 {
				continue
			}
			node.Children = pruned
			out = append(out, node)
			continue
		}
		if node.CommandID == "" {
			continue
		}
		if node.CommandID == routerSetupWizardCmdID || node.CommandID == setupOrchestratorCmdID {
			out = append(out, node)
			continue
		}
		if _, ok := commandByID(node.CommandID); !ok {
			continue
		}
		out = append(out, node)
	}
	return out
}

// simpleNodesAtPath returns the children visible at the model's current
// navigation path. An empty path returns the top-level command list.
func (m Model) simpleNodesAtPath() []simpleNode {
	nodes := simpleCommandTree()
	for _, segment := range m.simplePath {
		var next []simpleNode
		for _, node := range nodes {
			if node.Label == segment && len(node.Children) > 0 {
				next = node.Children
				break
			}
		}
		if next == nil {
			return nil
		}
		nodes = next
	}
	return nodes
}

// simpleVisibleEntries returns the rows shown in the Config panel for the
// current path. When the path is non-empty, a synthetic ".." row is prepended
// so users can click their way back without remembering Esc.
func (m Model) simpleVisibleEntries() []simpleListEntry {
	if m.simplePathIsSetup() {
		return m.simpleSetupEntries()
	}
	if m.simplePathIsTargetSelect() {
		return m.simpleTargetSelectEntries()
	}
	nodes := m.simpleNodesAtPath()
	entries := make([]simpleListEntry, 0, len(nodes)+1)
	if len(m.simplePath) > 0 {
		entries = append(entries, simpleListEntry{Label: "..", IsBack: true})
	} else {
		stopEntries := m.simpleStopEntries()
		if len(stopEntries) == 0 {
			entries = append(entries, m.simplePrimaryEntry())
		}
		entries = append(entries, stopEntries...)
	}
	for _, node := range nodes {
		entry := simpleListEntry{Label: node.Label}
		if len(node.Children) > 0 {
			entry.IsGroup = true
		} else {
			entry.CommandID = node.CommandID
		}
		entries = append(entries, entry)
	}
	return entries
}

// simpleSelectedEntry returns the currently highlighted row, with bounds
// checking. Returns false when the panel has no entries at all.
func (m Model) simpleSelectedEntry() (simpleListEntry, bool) {
	entries := m.simpleVisibleEntries()
	if len(entries) == 0 {
		return simpleListEntry{}, false
	}
	idx := clampInt(m.simpleRow, 0, len(entries)-1)
	return entries[idx], true
}

// simplePushPath descends into the named group, resetting cursor and
// accounting for the back row that will appear at the new level.
func (m *Model) simplePushPath(label string) {
	m.simplePath = append(m.simplePath, label)
	m.simpleRow = 1 // skip the synthetic ".." back row
	if len(m.simpleVisibleEntries()) <= 1 {
		m.simpleRow = 0
	}
}

// simplePopPath ascends to the parent level. Returns true when navigation
// happened so callers can decide whether to consume the keypress.
func (m *Model) simplePopPath() bool {
	if len(m.simplePath) == 0 {
		return false
	}
	m.simplePath = m.simplePath[:len(m.simplePath)-1]
	m.simpleRow = 0
	return true
}

// simplePathLabel renders the current path as a space-joined string ("router
// provider"), used for the Config panel footer and the section-3 breadcrumb.
func (m Model) simplePathLabel() string {
	if len(m.simplePath) == 0 {
		return ""
	}
	return strings.Join(m.simplePath, " ")
}

// simpleAllLeafCommandIDs walks the tree depth-first and returns every leaf's
// catalog ID. Used to populate the command palette in simple mode.
func simpleAllLeafCommandIDs() []string {
	var out []string
	var walk func(nodes []simpleNode)
	walk = func(nodes []simpleNode) {
		for _, node := range nodes {
			if len(node.Children) > 0 {
				walk(node.Children)
				continue
			}
			if node.CommandID != "" {
				out = append(out, node.CommandID)
			}
		}
	}
	walk(simpleCommandTree())
	return out
}

func (m Model) simpleProgress() (string, int, int, string) {
	if task := m.simpleActiveTask(); task != nil {
		done, total := simpleTaskProgress(*task)
		return "Task", done, total, fmt.Sprintf("%s · %s · %s", task.RunID, task.Status, task.SandboxID)
	}
	items := m.simpleReadiness()
	done := 0
	for _, item := range items {
		if item.ok {
			done++
		}
	}
	next := "ready to run a task"
	for _, item := range items {
		if !item.ok {
			next = "next: " + item.label + " · " + item.detail
			break
		}
	}
	return "Readiness", done, len(items), next
}

func (m *Model) setSimpleProgressTarget() tea.Cmd {
	var cmd tea.Cmd
	m.simpleProg, cmd = m.simpleProg.SetPercent(m.simpleProgressPercent())
	return cmd
}

func (m Model) simpleProgressPercent() float64 {
	_, done, total, _ := m.simpleProgress()
	if total <= 0 {
		return 0
	}
	return float64(done) / float64(total)
}

type simpleReadyItem struct {
	label  string
	ok     bool
	detail string
}

type simpleCheckpoint struct {
	label string
	state string
}

const (
	checkpointDone    = "done"
	checkpointCurrent = "current"
	checkpointPending = "pending"
)

func (m Model) simpleProgressCheckpoints() []simpleCheckpoint {
	if task := m.simpleActiveTask(); task != nil {
		return simpleTaskCheckpoints(*task)
	}
	items := m.simpleReadiness()
	out := make([]simpleCheckpoint, 0, len(items))
	for _, item := range items {
		state := checkpointPending
		if item.ok {
			state = checkpointDone
		}
		out = append(out, simpleCheckpoint{label: item.label, state: state})
	}
	return out
}

func simpleCheckpointLine(title string, done, total int, checkpoints []simpleCheckpoint, width int, showCount bool) string {
	parts := make([]string, 0, len(checkpoints)+1)
	if showCount {
		parts = append(parts, ui.Accent(fmt.Sprintf("%s %d/%d", title, done, total)))
	}
	for _, checkpoint := range checkpoints {
		parts = append(parts, renderSimpleCheckpoint(checkpoint))
	}
	return ui.Truncate(strings.Join(parts, "  "), width)
}

func renderSimpleCheckpoint(checkpoint simpleCheckpoint) string {
	switch checkpoint.state {
	case checkpointDone:
		return ui.Success("● " + checkpoint.label)
	case checkpointCurrent:
		return ui.Warning("◐ " + checkpoint.label)
	default:
		return ui.StatusMuted("○ " + checkpoint.label)
	}
}

func (m Model) simpleReadiness() []simpleReadyItem {
	auth := strings.TrimSpace(m.snap.AuthStatus)
	if auth == "" {
		auth = "unknown"
	}
	gatewayReady, gatewayDetail := m.simpleReadyGateway()
	routerReady, routerDetail := m.simpleReadyRouter()
	targetDetail, targetReady := m.simpleReadyTarget()
	return []simpleReadyItem{
		{label: "auth", ok: strings.EqualFold(auth, "ok"), detail: auth},
		{label: "gateway", ok: gatewayReady, detail: gatewayDetail},
		{label: "router", ok: routerReady, detail: routerDetail},
		{label: "target", ok: targetReady, detail: targetDetail},
	}
}

func (m Model) simpleReadyRouter() (bool, string) {
	routerReady, routerDetail := m.simpleReadyRouterService()
	providerReady, providerDetail := m.simpleReadyProvider()
	routeReady := len(m.snap.Routes) > 0
	routeDetail := fmt.Sprintf("%d configured", len(m.snap.Routes))
	return routerReady && providerReady && routeReady, routerStageDetail(
		simpleReadyItem{ok: routerReady, detail: routerDetail},
		simpleReadyItem{ok: providerReady, detail: providerDetail},
		simpleReadyItem{ok: routeReady, detail: routeDetail},
	)
}

func (m Model) simpleReadyRouterService() (bool, string) {
	router := strings.TrimSpace(m.snap.Router)
	if router == "" {
		router = strings.TrimSpace(m.snap.RouterHealth)
	}
	return strings.Contains(strings.ToLower(router), "running") || strings.EqualFold(m.snap.RouterHealth, "ok"), orDefault(router, "unknown")
}

func (m Model) simpleReadyGateway() (bool, string) {
	gateway := strings.TrimSpace(m.snap.Gateway)
	detail := orDefault(gateway, "unknown")
	lower := strings.ToLower(gateway)
	return strings.Contains(lower, "connected") || strings.Contains(lower, "running"), detail
}

func (m Model) simpleReadyProvider() (bool, string) {
	if len(m.snap.Providers) == 0 {
		return false, "0 configured"
	}
	missing := 0
	for _, provider := range m.snap.Providers {
		if strings.EqualFold(strings.TrimSpace(provider.Status), "missing") {
			missing++
		}
	}
	if missing > 0 {
		return false, fmt.Sprintf("%d missing key · router > provider > update/delete", missing)
	}
	return true, fmt.Sprintf("%d configured", len(m.snap.Providers))
}

// simpleReadyTarget reports whether the active target pair is operationally
// ready (sandbox in Ready state and VM SSH up). The returned detail is
// suitable for the readiness chip and explains why a linked-but-degraded
// target is not yet ready.
func (m Model) simpleReadyTarget() (string, bool) {
	pair := m.selectedTargetPair()
	if pair.SandboxID == "" || pair.VMID == "" {
		return "no linked target", false
	}
	label := m.targetPairLabel(pair)
	if sb := m.sandboxState(pair.SandboxID); sb != state.SandboxReady {
		return fmt.Sprintf("%s (sandbox %s)", label, orDefault(string(sb), "unknown")), false
	}
	if ssh := m.vmSSHState(pair.VMID); ssh != state.SSHUp {
		return fmt.Sprintf("%s (ssh %s)", label, orDefault(string(ssh), "unknown")), false
	}
	return label, true
}

// isTaskActive reports whether a task status counts as in-flight.
func isTaskActive(s state.TaskStatus) bool {
	switch s {
	case state.TaskQueued, state.TaskRunning, state.TaskPlanning, state.TaskExecuting:
		return true
	default:
		return false
	}
}

func (m Model) simpleActiveTask() *state.Task {
	sandbox := m.selectedTargetPair().SandboxID
	for i := range m.snap.Tasks {
		if isTaskActive(m.snap.Tasks[i].Status) && (sandbox == "" || m.snap.Tasks[i].SandboxID == sandbox) {
			return &m.snap.Tasks[i]
		}
	}
	return nil
}

// simpleActiveTasks returns every task currently in flight, in snapshot order
// (newest-first, since StartTask prepends). Used to drive the per-target stop
// row and to test whether a confirmed run is still active.
func (m Model) simpleActiveTasks() []state.Task {
	var out []state.Task
	for i := range m.snap.Tasks {
		if isTaskActive(m.snap.Tasks[i].Status) {
			out = append(out, m.snap.Tasks[i])
		}
	}
	return out
}

// simpleRunActive reports whether the given run is still in flight, used to
// auto-dismiss a stop-confirm once its target run ends.
func (m Model) simpleRunActive(runID string) bool {
	for _, t := range m.simpleActiveTasks() {
		if t.RunID == runID {
			return true
		}
	}
	return false
}

// simpleStopEntries builds the pinned "Stop <runID>" row(s) for tasks running
// on the currently selected target. Scoping to the selected target keeps the
// navigator to a single stop control instead of one row per active task across
// every target; switching targets in the Targets pane moves the control to that
// target's running task. Selecting a row raises the shared y/n stop-confirm.
func (m Model) simpleStopEntries() []simpleListEntry {
	sandbox := m.selectedTargetPair().SandboxID
	if sandbox == "" {
		return nil
	}
	var entries []simpleListEntry
	for _, t := range m.simpleActiveTasks() {
		if t.SandboxID != sandbox {
			continue
		}
		entries = append(entries, simpleListEntry{
			Label:     ui.Danger("■ Stop " + t.RunID),
			Detail:    string(t.Status),
			StopRunID: t.RunID,
		})
	}
	return entries
}

func simpleTaskProgress(task state.Task) (int, int) {
	order := phaseOrder(task.Phase)
	if order < 0 {
		order = 0
	}
	return order + 1, len(taskPhaseLabels)
}

func simpleTaskCheckpoints(task state.Task) []simpleCheckpoint {
	active := displayPhase(task.Phase)
	out := make([]simpleCheckpoint, 0, len(taskPhaseLabels))
	for _, label := range taskPhaseLabels {
		state := checkpointPending
		switch {
		case phaseOrder(label) < phaseOrder(task.Phase):
			state = checkpointDone
		case label == active:
			state = checkpointCurrent
		}
		out = append(out, simpleCheckpoint{label: label, state: state})
	}
	return out
}

func selectedWindowStart(selected, total, visible int) int {
	if visible <= 0 || total <= visible {
		return 0
	}
	if selected < 0 {
		selected = 0
	}
	if selected >= total {
		selected = total - 1
	}
	start := selected - visible/2
	if start < 0 {
		return 0
	}
	if start+visible > total {
		return total - visible
	}
	return start
}

func clampInt(value, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if value < lo {
		return lo
	}
	if value > hi {
		return hi
	}
	return value
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
