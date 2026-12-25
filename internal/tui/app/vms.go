// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package byovm renders the BYOVM tab: external VMs reached over SSH with an
// agent install status pill, capability flags, and a simple add-target form.
package app

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

// vmsRuntimeAPI is the subset of *state.Runtime the BYOVM tab needs.
type vmsRuntimeAPI interface {
	AddBYOVM(state.VMAddRequest) string
	CreateVM(state.VMCreateRequest) string
	TestBYOVM(id string)
	DownVM(id string)
	ListVMs()
	RemoveVM(id string)
	DismissVM(id string)
	OpenVMDashboard()
}

type formMode string

const (
	formModeAddRemote formMode = "add-remote"
	formModeAddLocal  formMode = "add-local"
)

// addStage tracks the multi-step "add VM" chooser: pick a kind, then (for
// Multipass) pick create-new vs import-existing.
type addStage string

const (
	addStageNone      addStage = ""
	addStageKind      addStage = "kind"
	addStageMultipass addStage = "multipass"
)

const (
	kindChoiceMultipass = "multipass"
	kindChoiceBYOVM     = "byovm"
)

const (
	addChoiceCreateLocal = "create-local"
	addChoiceLocal       = "add-local"
)

// Model is the BYOVM tab.
type vmsScreen struct {
	runtime           vmsRuntimeAPI
	snap              state.Snapshot
	cursor            int
	form              ui.Form
	hasForm           bool
	formMode          formMode
	addChooser        ui.SelectList
	addStage          addStage
	confirmDown       string
	confirmRemove     string
	pendingSelectVMID string
	toast             string
	toastTS           time.Time
}

// New constructs the BYOVM tab.
func newVMsScreen(runtime vmsRuntimeAPI) vmsScreen {
	return vmsScreen{runtime: runtime}
}

// Init is a no-op.
func (m vmsScreen) Init() tea.Cmd { return nil }

// CapturesGlobalKeys reports whether key input belongs to this tab before
// global app shortcuts such as 1-6 tab switching.
func (m vmsScreen) CapturesGlobalKeys() bool {
	return m.addStage != addStageNone || m.hasForm || m.confirmDown != "" || m.confirmRemove != ""
}

// Title for the tab strip.
func (m vmsScreen) Title() string { return "VMs" }

// ShortHelp returns footer hints for the current mode.
func (m vmsScreen) ShortHelp() []ui.KeyHint {
	if m.addStage != addStageNone {
		esc := ui.Hint("Esc", "cancel")
		if m.addStage == addStageMultipass {
			esc = ui.Hint("Esc", "back")
		}
		return []ui.KeyHint{ui.Hint("↑↓", "option"), ui.Hint("⏎", "choose"), esc}
	}
	if m.hasForm {
		return []ui.KeyHint{ui.Hint("Tab", "next"), ui.Hint("⏎", "advance"), ui.Hint("^S", "submit"), ui.Hint("Esc", "cancel")}
	}
	if m.confirmDown != "" {
		return []ui.KeyHint{ui.Hint("⏎", "confirm down"), ui.Hint("Esc", "cancel")}
	}
	if m.confirmRemove != "" {
		return []ui.KeyHint{ui.Hint("⏎", "confirm remove"), ui.Hint("Esc", "cancel")}
	}
	return []ui.KeyHint{
		ui.Hint("↑↓", "nav"),
		ui.Hint("a", "add"),
		ui.Hint("l", "list"),
		ui.Hint("t", "test"), ui.Hint("r", "remove"), ui.Hint("d", "destroy"),
		ui.Hint("w", "dashboard"),
	}
}

// SetSnapshot refreshes the tab's current state.
func (m *vmsScreen) SetSnapshot(s state.Snapshot) {
	m.snap = s
	if m.pendingSelectVMID != "" {
		for i, vm := range s.BYOVMs {
			if vm.ID == m.pendingSelectVMID {
				m.cursor = i
				m.pendingSelectVMID = ""
				break
			}
		}
	}
	if m.cursor >= len(s.BYOVMs) {
		m.cursor = 0
	}
	if m.confirmDown != "" && !snapshotHasVM(s, m.confirmDown) {
		m.confirmDown = ""
	}
	if m.confirmRemove != "" && !snapshotHasVM(s, m.confirmRemove) {
		m.confirmRemove = ""
	}
}

// Update handles key events.
func (m vmsScreen) Update(msg tea.Msg) (vmsScreen, tea.Cmd) {
	if m.addStage != addStageNone {
		return m.updateAddChooser(msg)
	}
	if m.hasForm {
		return m.updateVMForm(msg)
	}
	if key, ok := msg.(tea.KeyMsg); ok {
		return m.handleVMKey(key), nil
	}
	return m, nil
}

func (m vmsScreen) updateAddChooser(msg tea.Msg) (vmsScreen, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok && key.String() == "esc" {
		if m.addStage == addStageMultipass {
			m.addStage = addStageKind
			m.addChooser = newKindChooser()
			return m, nil
		}
		m.addStage = addStageNone
		return m, nil
	}
	chooser, action := m.addChooser.Update(msg)
	m.addChooser = chooser
	if action.Option.Disabled {
		m.setToast(action.Option.Label + " is not implemented yet")
		return m, nil
	}
	if action.Selected {
		return m.selectAddOption(action.Option.ID)
	}
	return m, nil
}

func (m vmsScreen) updateVMForm(msg tea.Msg) (vmsScreen, tea.Cmd) {
	updated, cmd := m.form.Update(msg)
	m.form = updated
	if m.form.Submitted() {
		m.submitVMForm(m.form.Values())
		m.closeVMForm()
	} else if m.form.Canceled() {
		m.closeVMForm()
	}
	return m, cmd
}

func (m *vmsScreen) submitVMForm(values map[string]string) {
	switch m.formMode {
	case formModeAddRemote:
		req := addRemoteRequestFromValues(values)
		m.pendingSelectVMID = m.runtime.AddBYOVM(req)
		m.setToast(fmt.Sprintf("registering remote VM %s", req.Name))
	case formModeAddLocal:
		req := addLocalRequestFromValues(values)
		m.pendingSelectVMID = m.runtime.AddBYOVM(req)
		m.setToast(fmt.Sprintf("registering local VM %s", req.Name))
	}
}

func (m *vmsScreen) closeVMForm() {
	m.hasForm = false
	m.formMode = ""
}

func (m vmsScreen) handleVMKey(key tea.KeyMsg) vmsScreen {
	if m.confirmDown != "" {
		return m.handleDownConfirmation(key.String())
	}
	if m.confirmRemove != "" {
		return m.handleRemoveConfirmation(key.String())
	}
	return m.handleVMAction(key.String())
}

func (m vmsScreen) handleDownConfirmation(key string) vmsScreen {
	id := m.confirmDown
	switch key {
	case "enter":
		m.runtime.DownVM(id)
		m.confirmDown = ""
		m.setToast(fmt.Sprintf("destroying %s", id))
	case "esc":
		m.confirmDown = ""
		m.setToast(fmt.Sprintf("canceled VM destroy for %s", id))
	}
	return m
}

func (m vmsScreen) handleRemoveConfirmation(key string) vmsScreen {
	id := m.confirmRemove
	switch key {
	case "enter":
		return m.confirmVMRemoval(id)
	case "esc":
		m.confirmRemove = ""
		m.setToast(fmt.Sprintf("canceled VM remove for %s", id))
	}
	return m
}

func (m vmsScreen) confirmVMRemoval(id string) vmsScreen {
	if vm := m.vmByID(id); vm != nil && isPendingVMID(id) {
		m.runtime.DismissVM(id)
		m.confirmRemove = ""
		m.setToast(fmt.Sprintf("removed failed VM %s", vm.Name))
		return m
	}
	m.runtime.RemoveVM(id)
	m.confirmRemove = ""
	m.setToast(fmt.Sprintf("removing %s", id))
	return m
}

func (m vmsScreen) handleVMAction(key string) vmsScreen {
	switch key {
	case "up", "k":
		return m.moveVMSelection(-1)
	case "down", "j":
		return m.moveVMSelection(1)
	case "a":
		m.addChooser = newKindChooser()
		m.addStage = addStageKind
	case "l":
		m.runtime.ListVMs()
		m.setToast("vm list requested")
	case "t":
		m.testSelectedVM()
	case "r":
		m.requestSelectedVMRemoval()
	case "d", "delete", "backspace":
		m.requestSelectedVMDown()
	case "w":
		m.runtime.OpenVMDashboard()
		m.setToast("vm dashboard requested")
	}
	return m
}

func (m vmsScreen) moveVMSelection(delta int) vmsScreen {
	if count := len(m.snap.BYOVMs); count > 0 {
		m.cursor = (m.cursor + delta + count) % count
	}
	return m
}

func (m *vmsScreen) testSelectedVM() {
	if vm := m.selectedRegisteredVM(); vm != nil {
		m.runtime.TestBYOVM(vm.ID)
		m.setToast(fmt.Sprintf("testing %s…", vm.Name))
	}
}

func (m *vmsScreen) requestSelectedVMRemoval() {
	if vm := m.selected(); vm != nil {
		m.confirmRemove = vm.ID
		m.setToast(fmt.Sprintf("confirm VM remove for %s", vm.Name))
	}
}

func (m *vmsScreen) requestSelectedVMDown() {
	if vm := m.selectedRegisteredVM(); vm != nil {
		m.confirmDown = vm.ID
		m.setToast(fmt.Sprintf("confirm VM destroy for %s", vm.Name))
	}
}

// Overlay returns the add/create form card, or "" when closed.
func (m vmsScreen) Overlay() string {
	switch m.addStage {
	case addStageKind:
		return ui.Overlay(76, chooserView("Add VM · choose kind", m.addChooser))
	case addStageMultipass:
		return ui.Overlay(76, chooserView("Multipass VM", m.addChooser))
	}
	if !m.hasForm {
		return ""
	}
	return ui.NewModalForm(m.form, ui.WithModalFormWidth(60)).Card()
}

// View renders the tab.
func (m vmsScreen) View(width, bodyHeight int) string {
	var b strings.Builder
	b.WriteString(m.renderTable(width, vmTableHeight(bodyHeight)))
	b.WriteString("\n")
	b.WriteString(m.renderDetail(width))
	if time.Since(m.toastTS) < 4*time.Second && m.toast != "" {
		b.WriteString("\n")
		b.WriteString(ui.Accent("  » " + m.toast))
	}
	return b.String()
}

func vmTableHeight(bodyHeight int) int {
	tableHeight := bodyHeight - 10
	if tableHeight < 3 {
		return 3
	}
	return tableHeight
}

func (m vmsScreen) renderTable(width, height int) string {
	tableRows := m.vmTableRows()
	cols, widths := vmTableColumns(width, tableRows)
	capWidth := widths[4]
	rows := make([]ui.Row, 0, len(tableRows))
	for _, row := range tableRows {
		rows = append(rows, ui.Row{
			ui.FitText(row.name, widths[0]),
			ui.FitText(row.access, widths[1]),
			ui.PillAt(row.ssh, widths[2]),
			ui.PillAt(row.agent, widths[3]),
			ui.FitText(row.caps, capWidth),
			ui.FitText(row.lastSeen, widths[5]),
		})
	}
	body := ui.Table{Columns: cols, Rows: rows, Selected: m.cursor, Cursor: true, Empty: "no VM targets"}.View()
	return ui.Panel{Title: "VM Targets", TitleRule: true, Body: body, Width: width, Height: height, Focused: true}.View()
}

type vmTableRow struct {
	name     string
	access   string
	ssh      string
	agent    string
	caps     string
	lastSeen string
}

func (m vmsScreen) vmTableRows() []vmTableRow {
	rows := make([]vmTableRow, 0, len(m.snap.BYOVMs))
	for _, b := range m.snap.BYOVMs {
		rows = append(rows, vmTableRow{
			name:     b.Name,
			access:   vmAccessLabel(b),
			ssh:      vmSSHStatusLabel(b.SSH),
			agent:    vmAgentStatusLabel(b),
			caps:     vmCapabilitiesLabel(b.Caps),
			lastSeen: vmLastSeen(m.snap.Now, b.LastSeen),
		})
	}
	return rows
}

func vmCapabilitiesLabel(caps []string) string {
	if len(caps) == 0 {
		return "—"
	}
	short := make([]string, 0, len(caps))
	for _, c := range caps {
		switch c {
		case "computer_use":
			short = append(short, "computer")
		case "browser_use":
			short = append(short, "browser")
		case "terminal_use":
			short = append(short, "terminal")
		default:
			short = append(short, c)
		}
	}
	return strings.Join(short, " · ")
}

func vmTableColumns(width int, rows []vmTableRow) ([]ui.Column, []int) {
	widths := vmTableContentWidths(width, rows)
	cols := []ui.Column{
		{Title: "name", Width: widths[0]},
		{Title: "access", Width: widths[1]},
		{Title: "ssh", Width: widths[2]},
		{Title: "agent", Width: widths[3]},
		{Title: "capabilities", Width: widths[4]},
		{Title: "last seen", Width: widths[5]},
	}
	return cols, widths
}

func vmTableContentWidths(width int, rows []vmTableRow) []int {
	headers := []string{"name", "access", "ssh", "agent", "capabilities", "last seen"}
	widths := make([]int, len(headers))
	for i, header := range headers {
		widths[i] = ui.Width(header)
	}
	for _, row := range rows {
		widths[0] = maxInt(widths[0], ui.Width(row.name))
		widths[1] = maxInt(widths[1], ui.Width(row.access))
		widths[2] = maxInt(widths[2], statusPillWidth(row.ssh))
		widths[3] = maxInt(widths[3], statusPillWidth(row.agent))
		widths[4] = maxInt(widths[4], ui.Width(row.caps))
		widths[5] = maxInt(widths[5], ui.Width(row.lastSeen))
	}

	maxWidths := []int{28, 28, 14, 22, 36, 10}
	minWidths := []int{4, 4, 3, 5, 6, 4}
	for i := range widths {
		widths[i] = minInt(widths[i], maxWidths[i])
	}

	budget := ui.PanelInnerWidth(width) - 2 - (len(widths) - 1)
	if budget < len(widths) {
		budget = len(widths)
	}
	shrinkVMTableWidths(widths, minWidths, budget)
	return widths
}

func statusPillWidth(status string) int {
	return ui.Width(ui.PlainPill(status))
}

func shrinkVMTableWidths(widths, minWidths []int, budget int) {
	for sumVMTableWidths(widths) > budget {
		idx := widestVMTableColumn(widths, minWidths)
		if idx < 0 {
			return
		}
		widths[idx]--
	}
}

func widestVMTableColumn(widths, minWidths []int) int {
	idx := -1
	for i, width := range widths {
		if width <= minWidths[i] {
			continue
		}
		if idx < 0 || width > widths[idx] {
			idx = i
		}
	}
	return idx
}

func sumVMTableWidths(widths []int) int {
	total := 0
	for _, width := range widths {
		total += width
	}
	return total
}

func vmAccessLabel(b state.BYOVM) string {
	if b.Port > 0 {
		return fmt.Sprintf("ssh:%d", b.Port)
	}
	return "ssh"
}

func (m vmsScreen) renderDetail(width int) string {
	b := m.selected()
	if b == nil {
		return ui.Panel{Body: ui.Muted("no target selected"), Width: width}.View()
	}
	var body strings.Builder
	ssh := "access: " + vmAccessLabel(*b)
	if b.KeyPath != "" {
		ssh += " · key configured"
	}
	if b.Jump != "" {
		ssh += " · jump configured"
	}
	body.WriteString(ui.Plain(ssh))
	body.WriteString("\n")
	body.WriteString(renderHealthLine(m.snap.Now, *b))
	body.WriteString("\n")
	body.WriteString(renderDashboardLine(m.snap.VMDashboardURL, width-12))
	body.WriteString("\n")
	if strings.TrimSpace(b.LastError) != "" {
		errW := width - 12
		if errW < 20 {
			errW = 20
		}
		body.WriteString(ui.Danger("error: "))
		body.WriteString(ui.Plain(ui.Wrap(b.LastError, errW)))
		body.WriteString("\n")
	}
	body.WriteString(ui.Muted("agent: VM-side helper process used by the CLI/TUI; tunnel tcp/8765 -> local"))
	body.WriteString("\n")
	caps := "—"
	if len(b.Caps) > 0 {
		caps = strings.Join(b.Caps, ", ")
	}
	body.WriteString(ui.Plain("capabilities: " + caps))
	body.WriteString("\n")
	body.WriteString(ui.Plain("linked sandboxes: " + formatLinkedSandboxes(b.BoundSandboxes)))
	if m.confirmDown == b.ID {
		body.WriteString("\n")
		body.WriteString(ui.Warning("Confirm destroy " + b.ID + "? Enter confirm · Esc cancel"))
	}
	if m.confirmRemove == b.ID {
		body.WriteString("\n")
		body.WriteString(ui.Warning("Confirm remove " + b.ID + "? Enter confirm · Esc cancel"))
	}
	return ui.Panel{Title: "detail · " + b.ID, Body: body.String(), Width: width}.View()
}

func renderDashboardLine(url string, width int) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return ui.Muted("dashboard: press w to start")
	}
	prefix := "dashboard: "
	suffix := " · press w to refresh"
	urlWidth := width - ui.Width(prefix) - ui.Width(suffix)
	if urlWidth >= 16 {
		return ui.Plain(prefix) + ui.Info(ui.Truncate(url, urlWidth)) + ui.Muted(suffix)
	}
	urlWidth = width - ui.Width(prefix)
	if urlWidth >= 16 {
		return ui.Plain(prefix) + ui.Info(ui.Truncate(url, urlWidth))
	}
	return ui.Plain("dashboard: running") + ui.Muted(suffix)
}

func renderHealthLine(now time.Time, b state.BYOVM) string {
	line := fmt.Sprintf("SSH: %s | Agent: %s", vmSSHStatusLabel(b.SSH), vmAgentStatusLabel(b))
	if checked := vmLastSeen(now, b.LastSeen); checked != "—" {
		line += " · last checked " + checked
	}
	switch b.SSH {
	case state.SSHTesting:
		return ui.Warning(line)
	case state.SSHUp:
		if b.Agent == state.AgentInstalled {
			return ui.Success(line)
		}
		return ui.Warning(line)
	case state.SSHDown:
		return ui.Danger(line)
	default:
		return ui.Muted(line)
	}
}

func vmSSHStatusLabel(status state.SSHState) string {
	switch status {
	case state.SSHUp:
		return "reachable"
	case state.SSHDown:
		return "unreachable"
	case state.SSHTesting:
		return "checking"
	case state.SSHUnknown:
		return "not checked"
	default:
		return string(status)
	}
}

func vmAgentStatusLabel(b state.BYOVM) string {
	switch b.Agent {
	case state.AgentInstalled:
		if b.SSH == state.SSHUp {
			return "running"
		}
		return "installed (inactive)"
	case state.AgentInstalling:
		return "installing"
	case state.AgentMissing:
		return "missing"
	case state.AgentRemoving:
		return "removing"
	case state.AgentFailed:
		return "failed"
	default:
		return string(b.Agent)
	}
}

func formatLinkedSandboxes(bindings []state.Binding) string {
	if len(bindings) == 0 {
		return "—"
	}
	order := []string{}
	rolesBySandbox := map[string][]string{}
	seen := map[string]struct{}{}
	for _, binding := range bindings {
		if binding.SandboxID == "" {
			continue
		}
		if _, ok := rolesBySandbox[binding.SandboxID]; !ok {
			order = append(order, binding.SandboxID)
		}
		role := shortRole(binding.Role)
		key := binding.SandboxID + "\x00" + role
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		rolesBySandbox[binding.SandboxID] = append(rolesBySandbox[binding.SandboxID], role)
	}
	if len(order) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(order))
	for _, sandboxID := range order {
		roles := rolesBySandbox[sandboxID]
		if len(roles) == 0 {
			parts = append(parts, sandboxID)
			continue
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", sandboxID, strings.Join(roles, ", ")))
	}
	return strings.Join(parts, "; ")
}

func shortRole(role state.BindingRole) string {
	switch role {
	case state.RoleTerminal:
		return "terminal"
	case state.RoleBrowser:
		return "browser"
	case state.RoleCUA:
		return "computer"
	default:
		return string(role)
	}
}

func (m vmsScreen) selected() *state.BYOVM {
	if m.cursor >= len(m.snap.BYOVMs) {
		return nil
	}
	b := m.snap.BYOVMs[m.cursor]
	return &b
}

func (m *vmsScreen) selectedRegisteredVM() *state.BYOVM {
	b := m.selected()
	if b == nil {
		return nil
	}
	if isPendingVMID(b.ID) {
		m.setToast(pendingVMActionMessage(*b))
		return nil
	}
	return b
}

func isPendingVMID(id string) bool {
	return strings.HasPrefix(id, "byovm-pending-") || strings.HasPrefix(id, "vm-pending-")
}

func pendingVMActionMessage(vm state.BYOVM) string {
	name := strings.TrimSpace(vm.Name)
	if name == "" {
		name = vm.ID
	}
	if strings.TrimSpace(vm.LastError) != "" || vm.Agent == state.AgentFailed {
		return fmt.Sprintf("%s was not registered; fix the add error and add it again", name)
	}
	return fmt.Sprintf("%s is still being registered; wait for vm add to finish", name)
}

func (m vmsScreen) vmByID(id string) *state.BYOVM {
	for _, vm := range m.snap.BYOVMs {
		if vm.ID == id {
			copy := vm
			return &copy
		}
	}
	return nil
}

// SelectedVMID returns the currently highlighted VM target, if any.
func (m vmsScreen) SelectedVMID() string {
	if b := m.selected(); b != nil {
		return b.ID
	}
	return ""
}

func snapshotHasVM(s state.Snapshot, id string) bool {
	for _, vm := range s.BYOVMs {
		if vm.ID == id {
			return true
		}
	}
	return false
}

func (m *vmsScreen) setToast(s string) {
	m.toast = s
	m.toastTS = time.Now()
}

func (m vmsScreen) selectAddOption(id string) (vmsScreen, tea.Cmd) {
	switch m.addStage {
	case addStageKind:
		return m.selectKind(id)
	case addStageMultipass:
		return m.selectMultipassAction(id)
	default:
		return m, nil
	}
}

func (m vmsScreen) selectKind(id string) (vmsScreen, tea.Cmd) {
	switch id {
	case kindChoiceMultipass:
		m.addStage = addStageMultipass
		m.addChooser = newMultipassChooser()
		return m, nil
	case kindChoiceBYOVM:
		m.addStage = addStageNone
		m.form = newAddRemoteForm()
		m.formMode = formModeAddRemote
		m.hasForm = true
		return m, m.form.Init()
	default:
		return m, nil
	}
}

func (m vmsScreen) selectMultipassAction(id string) (vmsScreen, tea.Cmd) {
	m.addStage = addStageNone
	switch id {
	case addChoiceCreateLocal:
		m.runtime.CreateVM(state.VMCreateRequest{})
		m.setToast("creating VM")
		return m, nil
	case addChoiceLocal:
		m.form = newAddLocalForm()
		m.formMode = formModeAddLocal
		m.hasForm = true
		return m, m.form.Init()
	default:
		return m, nil
	}
}

func vmLastSeen(now, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 5*time.Second {
		return "just now"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(d.Hours()))
}
