// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

// taskPollIntervalSetter is the subset of *state.Runtime the Settings tab needs
// to commit preference changes. Kept minimal so tests can stub it.
type taskPollIntervalSetter interface {
	SetTaskPollInterval(d time.Duration)
}

// Package settings renders the Settings tab: guide and effective config.
// subView identifies which sub-section the user is viewing.
type subView int

const (
	subGuide subView = iota
	subGateway
	subConfig
	subPrefs
)

// subLabels is parallel to the subView values; index == subView.
var subLabels = []string{"Guide", "Gateway", "Config", "Preferences"}

// Model is the Settings tab.
type settingsScreen struct {
	runtime     taskPollIntervalSetter
	active      subView
	focus       focusMode
	guideScroll int
	gateway     gatewayView
	config      configView
	prefs       prefsView
	pendingCmd  string
}

// focusMode identifies whether the sub-nav or the sub-view body has focus.
type focusMode int

const (
	focusNav focusMode = iota
	focusBody
)

// New constructs a fresh Settings tab. runtime may be nil in tests that
// only exercise rendering; preference edits become no-ops in that case.
func newSettingsScreen(runtime taskPollIntervalSetter) settingsScreen {
	return settingsScreen{
		runtime: runtime,
		config:  newConfigView(),
		prefs:   newPrefsView(),
	}
}

// Init is a no-op.
func (m settingsScreen) Init() tea.Cmd { return nil }

// Title for the tab strip.
func (m settingsScreen) Title() string { return "Settings" }

// ShortHelp returns footer hints for the current focus mode and sub-view.
func (m settingsScreen) ShortHelp() []ui.KeyHint {
	nav := []ui.KeyHint{
		ui.Hint("↑↓", "sub-nav"), ui.Hint("⏎", "enter body"), ui.Hint("Esc", "back"),
	}
	if m.focus != focusBody {
		return nav
	}
	base := []ui.KeyHint{ui.Hint("←/Esc", "back")}
	switch m.active {
	case subGuide:
		return append(base, ui.Hint("↑↓", "scroll"), ui.Hint("PgUp/PgDn", "page"))
	case subGateway:
		return append(base, ui.Hint("↑↓", "action"), ui.Hint("⏎", "run"))
	case subConfig:
		return append(base, ui.Hint("↑↓", "scroll"), ui.Hint("PgUp/PgDn", "page"), ui.KeyHint{Key: "h/l", Desc: "fold"})
	case subPrefs:
		return append(base, ui.Hint("+/-", "adjust"), ui.Hint("0", "reset default"))
	}
	return base
}

// SetSnapshot pushes a fresh snapshot.
func (m *settingsScreen) SetSnapshot(s state.Snapshot) {
	m.gateway.setSnapshot(s)
	m.config.setNodes(s.Config)
	m.prefs.setFromSnapshot(s)
}

// Update handles key events.
func (m settingsScreen) Update(msg tea.Msg) (settingsScreen, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if m.focus == focusNav {
		return m.updateNavigation(key), nil
	}
	if key.String() == "esc" || key.String() == "left" {
		m.focus = focusNav
		return m, nil
	}
	m.updateSettingsBody(key)
	return m, nil
}

func (m settingsScreen) updateNavigation(msg tea.KeyMsg) settingsScreen {
	switch msg.String() {
	case "up", "k":
		if m.active > 0 {
			m.active--
		}
	case "down", "j":
		if int(m.active) < len(subLabels)-1 {
			m.active++
		}
	case "enter", "right", "l":
		m.focus = focusBody
	}
	return m
}

func (m *settingsScreen) updateSettingsBody(msg tea.KeyMsg) {
	switch m.active {
	case subGuide:
		m.guideScroll = updateGuideScroll(m.guideScroll, msg)
	case subGateway:
		var action gatewayAction
		m.gateway, action = m.gateway.update(msg)
		if action.CommandID != "" {
			m.pendingCmd = action.CommandID
		}
	case subConfig:
		m.config = m.config.update(msg)
	case subPrefs:
		m.prefs = m.prefs.update(msg, m.runtime)
	}
}

// View renders the tab.
func (m settingsScreen) View(width, bodyHeight int) string {
	const gap = 1
	navW := 20
	if width < 80 {
		navW = 18
	}
	bodyW := width - navW - gap

	nav := m.renderNav(navW, bodyHeight)
	body := m.renderBody(bodyW, bodyHeight)
	return ui.Columns{
		Panes: []ui.Pane{
			{Content: nav, Width: navW},
			{Content: body, Width: bodyW},
		},
		Width: width,
		Gap:   gap,
	}.View()
}

func (m settingsScreen) renderNav(width, height int) string {
	var b strings.Builder
	for i, l := range subLabels {
		line := "  " + l
		if subView(i) == m.active {
			if m.focus == focusNav {
				line = ui.Selected("› " + l)
			} else {
				line = ui.Accent("· " + l)
			}
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return ui.Panel{Title: "Settings", Body: b.String(), Width: width, Height: height, Focused: m.focus == focusNav}.View()
}

func (m settingsScreen) renderBody(width, height int) string {
	var body string
	switch m.active {
	case subGuide:
		body = renderGuide(width-4, height-4, m.guideScroll)
	case subGateway:
		body = m.gateway.view(width-4, height-4)
	case subConfig:
		body = m.config.view(width-4, height-4)
	case subPrefs:
		body = m.prefs.view(width - 4)
	}
	return ui.Panel{Body: body, Width: width, Height: height, Focused: m.focus == focusBody}.View()
}

func (m *settingsScreen) ConsumeCommand() string {
	id := m.pendingCmd
	m.pendingCmd = ""
	return id
}

type gatewayAction struct {
	Label     string
	Detail    string
	CommandID string
}

type gatewayView struct {
	status string
	cursor int
}

var gatewayActions = []gatewayAction{
	{Label: "start", Detail: "gateway start", CommandID: "cli.gateway.start"},
	{Label: "status", Detail: "gateway status", CommandID: "cli.gateway.status"},
	{Label: "stop", Detail: "gateway stop", CommandID: "cli.gateway.stop"},
	{Label: "destroy", Detail: "gateway destroy", CommandID: "cli.gateway.destroy"},
	{Label: "info", Detail: "gateway info", CommandID: "cli.gateway.info"},
	{Label: "select", Detail: "gateway select", CommandID: "cli.gateway.select"},
}

func (v *gatewayView) setSnapshot(s state.Snapshot) {
	status := strings.TrimSpace(s.Router)
	if status == "" {
		status = strings.TrimSpace(s.RouterHealth)
	}
	v.status = orDefault(status, "unknown")
}

func (v gatewayView) update(msg tea.KeyMsg) (gatewayView, gatewayAction) {
	if len(gatewayActions) == 0 {
		return v, gatewayAction{}
	}
	switch msg.String() {
	case "up", "k":
		v.cursor = (v.cursor - 1 + len(gatewayActions)) % len(gatewayActions)
	case "down", "j":
		v.cursor = (v.cursor + 1) % len(gatewayActions)
	case "enter", "right", "l":
		v.cursor = clampInt(v.cursor, 0, len(gatewayActions)-1)
		return v, gatewayActions[v.cursor]
	}
	return v, gatewayAction{}
}

func (v gatewayView) view(width, height int) string {
	return v.viewWithTitle(width, height, true)
}

func (v gatewayView) viewWithTitle(width, height int, title bool) string {
	var b strings.Builder
	if title {
		b.WriteString(ui.PanelTitle("Gateway"))
		b.WriteString("\n")
	}
	b.WriteString(targetLine("status", orDefault(v.status, "unknown"), width))
	b.WriteString("\n\n")
	reserved := 3
	if title {
		reserved = 4
	}
	b.WriteString(ui.SimpleList{
		Items:    gatewayListItems(),
		Selected: clampInt(v.cursor, 0, len(gatewayActions)-1),
		Width:    width,
		Height:   maxInt(1, height-reserved),
	}.View())
	return b.String()
}

func gatewayListItems() []ui.SimpleListItem {
	items := make([]ui.SimpleListItem, 0, len(gatewayActions))
	for _, action := range gatewayActions {
		items = append(items, ui.SimpleListItem{Label: action.Label, Detail: action.Detail})
	}
	return items
}

// prefsView renders editable user preferences. Today the only setting is
// the cadence used to poll `task status` while a bridge session is live.
type prefsView struct {
	taskPollInterval time.Duration
}

const prefsPollStep = 250 * time.Millisecond

func newPrefsView() prefsView {
	return prefsView{taskPollInterval: state.TaskPollIntervalDefault}
}

func (v *prefsView) setFromSnapshot(s state.Snapshot) {
	if s.TaskPollIntervalMS <= 0 {
		v.taskPollInterval = state.TaskPollIntervalDefault
		return
	}
	v.taskPollInterval = time.Duration(s.TaskPollIntervalMS) * time.Millisecond
}

func (v prefsView) update(msg tea.KeyMsg, runtime taskPollIntervalSetter) prefsView {
	next := v.taskPollInterval
	switch msg.String() {
	case "+", "=", "right", "l":
		next = next + prefsPollStep
	case "-", "_", "left", "h":
		next = next - prefsPollStep
	case "0":
		next = state.TaskPollIntervalDefault
	default:
		return v
	}
	if next < state.TaskPollIntervalMin {
		next = state.TaskPollIntervalMin
	}
	if next > state.TaskPollIntervalMax {
		next = state.TaskPollIntervalMax
	}
	if runtime != nil {
		runtime.SetTaskPollInterval(next)
	}
	v.taskPollInterval = next
	return v
}

func (v prefsView) view(width int) string {
	var b strings.Builder
	b.WriteString(ui.PanelTitle("Preferences"))
	b.WriteString("\n")
	b.WriteString(ui.Muted("+/- adjust by 250ms · 0 reset to default · range " +
		formatPollDuration(state.TaskPollIntervalMin) + " – " +
		formatPollDuration(state.TaskPollIntervalMax)))
	b.WriteString("\n\n")

	rows := []ui.Row{{
		"Task status poll interval",
		ui.Accent(formatPollDuration(v.taskPollInterval)),
		ui.Muted("default " + formatPollDuration(state.TaskPollIntervalDefault)),
	}}
	keyW := 28
	valW := 12
	noteW := guideMax(20, width-keyW-valW-5)
	b.WriteString(ui.Table{
		Columns: []ui.Column{
			{Title: "setting", Width: keyW},
			{Title: "value", Width: valW},
			{Title: "notes", Width: noteW},
		},
		Rows:     rows,
		Selected: -1,
	}.View())
	return b.String()
}

func formatPollDuration(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return fmt.Sprintf("%.2fs", float64(d)/float64(time.Second))
}

type configView struct {
	roots    []state.ConfigNode
	flat     []flatNode
	cursor   int
	expanded map[string]bool
}

type flatNode struct {
	Depth    int
	Path     string
	HasChild bool
	Leaf     state.ConfigNode
}

func newConfigView() configView {
	return configView{expanded: map[string]bool{
		"tui":       true,
		"tasks":     true,
		"sandboxes": true,
		"vms":       true,
		"inference": true,
		"logs":      true,
		"paths":     true,
	}}
}

func (v *configView) setNodes(roots []state.ConfigNode) {
	v.roots = roots
	v.flat = nil
	for _, r := range roots {
		v.flatten(r, 0, "")
	}
	if v.cursor >= len(v.flat) {
		v.cursor = 0
	}
}

func (v *configView) flatten(n state.ConfigNode, depth int, parent string) {
	path := n.Key
	if parent != "" {
		path = parent + "." + n.Key
	}
	hasChild := len(n.Children) > 0
	v.flat = append(v.flat, flatNode{Depth: depth, Path: path, HasChild: hasChild, Leaf: n})
	if hasChild && v.expanded[path] {
		for _, c := range n.Children {
			v.flatten(c, depth+1, path)
		}
	}
}

func (v configView) update(msg tea.Msg) configView {
	key, ok := msg.(tea.KeyMsg)
	if !ok || len(v.flat) == 0 {
		return v
	}
	switch key.String() {
	case "up", "k":
		v.moveCursor(-1)
	case "down", "j":
		v.moveCursor(1)
	case "pgup":
		v.cursor = max(0, v.cursor-configPageSize)
	case "pgdown":
		v.cursor = min(len(v.flat)-1, v.cursor+configPageSize)
	case "home":
		v.cursor = 0
	case "end":
		v.cursor = max(0, len(v.flat)-1)
	case "h":
		v.collapseSelected()
	case "right", "l", "enter":
		v.expandSelected()
	}
	return v
}

func (v *configView) moveCursor(delta int) {
	if delta < 0 {
		if v.cursor > 0 {
			v.cursor--
		}
		return
	}
	if v.cursor < len(v.flat)-1 {
		v.cursor++
	}
}

func (v *configView) collapseSelected() {
	if v.cursor >= len(v.flat) {
		return
	}
	node := v.flat[v.cursor]
	if node.HasChild && v.expanded[node.Path] {
		v.expanded[node.Path] = false
		v.setNodes(v.roots)
	}
}

func (v *configView) expandSelected() {
	if v.cursor >= len(v.flat) {
		return
	}
	node := v.flat[v.cursor]
	if node.HasChild {
		v.expanded[node.Path] = true
		v.setNodes(v.roots)
	}
}

func (v configView) view(width, height int) string {
	var b strings.Builder
	b.WriteString(ui.PanelTitle("Effective Configuration"))
	b.WriteString("\n")
	b.WriteString(ui.Muted("h/l fold · ⏎ expand · origin in grey"))
	b.WriteString("\n\n")

	if len(v.flat) == 0 {
		b.WriteString(ui.Muted("no effective configuration available"))
		return b.String()
	}

	rowHeight := max(1, height-4)
	top := configVisibleTop(v.cursor, rowHeight, len(v.flat))
	end := min(len(v.flat), top+rowHeight)
	for i := top; i < end; i++ {
		b.WriteString(renderConfigNode(v.flat[i], v.expanded, i == v.cursor, width))
		b.WriteString("\n")
	}
	if len(v.flat) > rowHeight {
		b.WriteString(ui.Muted(fmt.Sprintf("row %d-%d/%d · ↑↓ scroll · PgUp/PgDn page", top+1, end, len(v.flat))))
	}
	return b.String()
}

func renderConfigNode(node flatNode, expanded map[string]bool, selected bool, width int) string {
	marker := "  "
	if node.HasChild && expanded[node.Path] {
		marker = "▾ "
	} else if node.HasChild {
		marker = "▸ "
	}
	value, origin := configNodeValue(node)
	line := fmt.Sprintf("%s%s%s %s", strings.Repeat("  ", node.Depth), marker, ui.Plain(node.Leaf.Key+":"), value)
	line += " " + ui.Muted(origin)
	if selected {
		line = ui.Selected(line)
	}
	return ui.Truncate(line, width)
}

func configNodeValue(node flatNode) (string, string) {
	if node.HasChild {
		return "", ""
	}
	value := ui.Accent(node.Leaf.Value)
	if strings.TrimSpace(node.Leaf.Value) == "" {
		value = ui.Muted("(unset)")
	}
	origin := strings.TrimSpace(node.Leaf.Origin)
	if origin == "unset" {
		origin = ""
	} else if origin != "" {
		origin = "(" + origin + ")"
	}
	return value, origin
}

const configPageSize = 12

func configVisibleTop(cursor, height, total int) int {
	if total <= 0 || height <= 0 {
		return 0
	}
	if cursor < height {
		return 0
	}
	return min(cursor-height+1, max(0, total-height))
}

const guidePageSize = 16

func renderGuide(width, height, scroll int) string {
	lines := strings.Split(ui.Wrap(guideContent(width), width), "\n")
	if height <= 0 {
		height = 1
	}
	footer := ""
	if len(lines) > height {
		bodyH := guideMax(1, height-1)
		maxScroll := guideMax(0, len(lines)-bodyH)
		scroll = guideClamp(scroll, 0, maxScroll)
		end := guideMin(len(lines), scroll+bodyH)
		footer = ui.Muted(fmt.Sprintf("row %d-%d/%d · ↑↓ scroll · PgUp/PgDn page", scroll+1, end, len(lines)))
		return strings.Join(lines[scroll:end], "\n") + "\n" + footer
	}
	return strings.Join(lines, "\n")
}

func guideContent(width int) string {
	var b strings.Builder
	b.WriteString(ui.PanelTitle("TUI Guide"))
	b.WriteString("\n")
	b.WriteString(ui.Muted("A compact map of the production surfaces currently wired in the terminal UI."))
	b.WriteString("\n\n")
	b.WriteString(guideSection("Primary Tabs", []guideRow{
		{"Tasks", "Create, inspect, and control task runs."},
		{"Sandboxes", "Create sandboxes and bind VM roles."},
		{"VMs", "Create or import Multipass VM targets."},
		{"Inference", "Manage providers, routes, and router lifecycle."},
		{"Logs", "Filter, search, follow, and inspect logs."},
		{"Settings", "Read this guide, gateway actions, config, and preferences."},
	}, width))
	b.WriteString("\n\n")
	b.WriteString(guideSection("Global Controls", []guideRow{
		{"1..6", "Jump directly to a tab."},
		{"Tab / Shift+Tab", "Cycle tabs unless the active tab owns focus."},
		{"Ctrl+K", "Open the command palette."},
		{"?", "Open keybinding help."},
		{"Esc", "Close overlays or step back from focused panes."},
	}, width))
	b.WriteString("\n\n")
	b.WriteString(guideSection("Status Rules", []guideRow{
		{"Focused panes", "Bright border or selected row owns the next keypress."},
		{"Disabled actions", "Muted rows are visible but not selectable."},
		{"Lower log pane", "PgUp/PgDn scroll logs when visible."},
	}, width))
	return b.String()
}

func updateGuideScroll(scroll int, msg tea.KeyMsg) int {
	switch msg.String() {
	case "up", "k":
		return guideMax(0, scroll-1)
	case "down", "j":
		return scroll + 1
	case "pgup":
		return guideMax(0, scroll-guidePageSize)
	case "pgdown":
		return scroll + guidePageSize
	case "home":
		return 0
	default:
		return scroll
	}
}

type guideRow struct {
	Key   string
	Guide string
}

func guideSection(title string, rows []guideRow, width int) string {
	keyW := 18
	if width < 72 {
		keyW = 14
	}
	tableRows := make([]ui.Row, 0, len(rows))
	for _, row := range rows {
		tableRows = append(tableRows, ui.Row{row.Key, row.Guide})
	}
	return ui.Title(title) + "\n" + ui.Table{
		Columns: []ui.Column{
			{Title: "area", Width: keyW},
			{Title: "guide", Width: guideMax(20, width-keyW-5)},
		},
		Rows:     tableRows,
		Selected: -1,
	}.View()
}

func guideMax(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func guideMin(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func guideClamp(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
