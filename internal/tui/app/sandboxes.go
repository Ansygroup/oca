// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"time"
)

// Package sandboxes renders the Sandboxes tab: managed sandbox list, a
// VM-first assignment editor, and a detail panel beneath the editor row.
// A multi-step provision form overlays the whole tab when opened.
const managedSandboxPackageName = "noca-ubuntu-24.04"

// sandboxesRuntimeAPI is the subset of *state.Runtime the Sandboxes tab needs.
// It combines the sandbox lifecycle API with the binding-editor API.
type sandboxesRuntimeAPI interface {
	ProvisionSandbox(name, region, image string) string
	ProvisionSandboxWithOptions(req state.SandboxCreateRequest) string
	EditSandbox(id string, req state.SandboxEditRequest)
	DestroySandbox(id string)
	FetchSandboxLog(id string)
	BindingEditorRuntimeAPI
}

type sandboxFormMode string

const (
	sandboxFormProvision sandboxFormMode = "provision"
	sandboxFormEdit      sandboxFormMode = "edit"
)

// Model is the Sandboxes tab.
type sandboxesScreen struct {
	runtime    sandboxesRuntimeAPI
	snap       state.Snapshot
	cursor     int
	form       ui.Form
	hasForm    bool
	formMode   sandboxFormMode
	formTarget string
	inspect    bool
	toast      string
	toastTS    time.Time

	editor BindingEditor
}

// New constructs a Sandboxes tab.
func newSandboxesScreen(runtime sandboxesRuntimeAPI) sandboxesScreen {
	return sandboxesScreen{
		runtime: runtime,
		editor:  newBindingEditor(runtime),
	}
}

// Init is a no-op.
func (m sandboxesScreen) Init() tea.Cmd { return nil }

// CapturesGlobalKeys reports whether key input belongs to this tab before
// global app shortcuts such as 1-6 tab switching.
func (m sandboxesScreen) CapturesGlobalKeys() bool { return m.hasForm }

// UsesLocalTabNavigation reports that Tab moves focus into and out of the
// binding editor instead of switching app tabs.
func (m sandboxesScreen) UsesLocalTabNavigation() bool { return true }

// Title for the tab strip.
func (m sandboxesScreen) Title() string { return "Sandboxes" }

// ShortHelp returns the per-tab footer hints.
func (m sandboxesScreen) ShortHelp() []ui.KeyHint {
	if m.hasForm {
		return []ui.KeyHint{
			ui.Hint("Tab", "next"), ui.Hint("⇧Tab", "prev"),
			ui.Hint("⏎", "advance"), ui.Hint("^S", "submit"),
			ui.Hint("Esc", "cancel"),
		}
	}
	if m.editor.InEditor() {
		return m.editor.ShortHelp()
	}
	return []ui.KeyHint{
		ui.Hint("↑↓", "nav"),
		ui.Hint("Tab/b", "link"),
		ui.Hint("n", "new"), ui.Hint("e", "edit"), ui.Hint("d", "destroy"),
		ui.Hint("l", "logs"), ui.Hint("i", "inspect"),
		ui.Hint("r", "reprovision"), ui.Hint("c", "clone"),
	}
}

// SetSnapshot refreshes the tab's view of runtime state and fans it out
// to the editor sub-model.
func (m *sandboxesScreen) SetSnapshot(s state.Snapshot) {
	m.snap = s
	m.editor.SetSnapshot(s)
	if len(s.Sandboxes) == 0 {
		m.cursor = 0
		m.editor.SetSelectedSandbox("")
		m.editor.Blur()
		return
	}
	if m.cursor >= len(s.Sandboxes) {
		m.cursor = len(s.Sandboxes) - 1
	}
	m.editor.SetSelectedSandbox(s.Sandboxes[m.cursor].ID)
}

// Update routes key events among the form overlay, the binding editor,
// and the left sandbox list in that priority order.
func (m sandboxesScreen) Update(msg tea.Msg) (sandboxesScreen, tea.Cmd) {
	if m.hasForm {
		return m.updateSandboxForm(msg)
	}

	if m.editor.InEditor() {
		var cmd tea.Cmd
		m.editor, cmd = m.editor.Update(msg)
		return m, cmd
	}

	if key, ok := msg.(tea.KeyMsg); ok {
		return m.handleSandboxKey(key)
	}
	return m, nil
}

func (m sandboxesScreen) updateSandboxForm(msg tea.Msg) (sandboxesScreen, tea.Cmd) {
	updated, cmd := m.form.Update(msg)
	m.form = updated
	if m.form.Submitted() {
		m.submitSandboxForm()
		m.closeSandboxForm()
	} else if m.form.Canceled() {
		m.closeSandboxForm()
	}
	return m, cmd
}

func (m *sandboxesScreen) submitSandboxForm() {
	values := m.form.Values()
	if m.formMode == sandboxFormEdit {
		m.runtime.EditSandbox(m.formTarget, editRequestFromValues(values))
		m.setToast("sandbox edit requested")
		return
	}
	m.runtime.ProvisionSandboxWithOptions(provisionRequestFromValues(values))
	m.setToast("provisioning requested")
}

func (m *sandboxesScreen) closeSandboxForm() {
	m.hasForm = false
	m.formMode = ""
	m.formTarget = ""
}

func (m sandboxesScreen) handleSandboxKey(key tea.KeyMsg) (sandboxesScreen, tea.Cmd) {
	switch key.String() {
	case "up", "k":
		return m.moveSandboxSelection(-1), nil
	case "down", "j":
		return m.moveSandboxSelection(1), nil
	case "tab", "shift+tab", "b":
		if m.selected() != nil {
			m.editor.Focus()
		}
	case "n":
		return m.openProvisionSandboxForm()
	case "e":
		return m.openEditSandboxForm()
	case "d":
		m.destroySelectedSandbox()
	case "i":
		m.inspect = !m.inspect
	case "l":
		m.fetchSelectedSandboxLog()
	case "r":
		m.reprovisionSelectedSandbox()
	case "c":
		m.cloneSelectedSandbox()
	}
	return m, nil
}

func (m sandboxesScreen) moveSandboxSelection(delta int) sandboxesScreen {
	if count := len(m.snap.Sandboxes); count > 0 {
		m.cursor = (m.cursor + delta + count) % count
		m.editor.SetSelectedSandbox(m.snap.Sandboxes[m.cursor].ID)
	}
	return m
}

func (m sandboxesScreen) openProvisionSandboxForm() (sandboxesScreen, tea.Cmd) {
	m.form = NewProvisionForm()
	m.formMode = sandboxFormProvision
	m.formTarget = ""
	m.hasForm = true
	return m, m.form.Init()
}

func (m sandboxesScreen) openEditSandboxForm() (sandboxesScreen, tea.Cmd) {
	sandbox := m.selected()
	if sandbox == nil {
		return m, nil
	}
	m.form = NewEditForm(*sandbox)
	m.formMode = sandboxFormEdit
	m.formTarget = sandbox.ID
	m.hasForm = true
	return m, m.form.Init()
}

func (m *sandboxesScreen) destroySelectedSandbox() {
	if sandbox := m.selected(); sandbox != nil {
		m.runtime.DestroySandbox(sandbox.ID)
		m.setToast(fmt.Sprintf("destroying %s", sandbox.ID))
	}
}

func (m *sandboxesScreen) fetchSelectedSandboxLog() {
	if sandbox := m.selected(); sandbox != nil {
		m.runtime.FetchSandboxLog(sandbox.ID)
		m.setToast(fmt.Sprintf("loading logs for %s", sandbox.ID))
	}
}

func (m *sandboxesScreen) reprovisionSelectedSandbox() {
	if sandbox := m.selected(); sandbox != nil {
		m.runtime.DestroySandbox(sandbox.ID)
		m.runtime.ProvisionSandbox(sandbox.Name+"-r", sandbox.Region, imageOverrideForProvision(*sandbox))
		m.setToast(fmt.Sprintf("reprovisioning %s", sandbox.ID))
	}
}

func (m *sandboxesScreen) cloneSelectedSandbox() {
	if sandbox := m.selected(); sandbox != nil {
		m.runtime.ProvisionSandbox(sandbox.Name+"-clone", sandbox.Region, imageOverrideForProvision(*sandbox))
		m.setToast(fmt.Sprintf("cloning from %s", sandbox.ID))
	}
}

func imageOverrideForProvision(sb state.Sandbox) string {
	image := strings.TrimSpace(sb.Image)
	switch image {
	case "", "managed", managedSandboxPackageName:
		return ""
	default:
		return image
	}
}

// Overlay returns the provision/edit form card, or "" when closed.
func (m sandboxesScreen) Overlay() string {
	if !m.hasForm {
		return ""
	}
	return ui.NewModalForm(m.form).Card()
}

// View renders the tab as:
//
//	row 1 (60 %):   [sandboxes | VMs | roles this VM can satisfy]
//	row 2 (40 %):   [          detail          ]
func (m sandboxesScreen) View(width, bodyHeight int) string {
	sbxW, rolesW, vmsW := ColumnWidths(width)

	editorH := (bodyHeight * 6) / 10
	if editorH < 12 {
		editorH = 12
	}
	detailH := bodyHeight - editorH - 1
	if detailH < 5 {
		detailH = 5
	}

	left := m.renderLeft(sbxW, editorH)
	right := m.editor.View(rolesW, vmsW, editorH)
	rightW := vmsW
	if rolesW != vmsW {
		rightW = rolesW + vmsW + 1
	}
	editorRow := ui.Columns{
		Panes: []ui.Pane{{Content: left, Width: sbxW}, {Content: right, Width: rightW}},
		Width: width,
		Gap:   1,
	}.View()

	detail := m.renderDetail(width, detailH, m.inspect)

	main := ui.Stack(editorRow, detail)
	if time.Since(m.toastTS) < 4*time.Second && m.toast != "" {
		main += "\n" + ui.Accent("  » "+m.toast)
	}
	return main
}

// ---- panes ----

func (m sandboxesScreen) renderLeft(width, height int) string {
	focused := !m.editor.InEditor()

	widths := ui.TableColumnWidths(width, true,
		ui.Track{Frac: 0.28, Min: 8, Max: 12},
		ui.Track{Frac: 0.44, Min: 10},
		ui.Track{Frac: 0.28, Min: 7, Max: 9},
	)
	cols := []ui.Column{
		{Title: "state", Width: widths[0]},
		{Title: "sandbox", Width: widths[1]},
		{Title: "interface", Width: widths[2]},
	}
	rows := make([]ui.Row, 0, len(m.snap.Sandboxes))
	for _, sb := range m.snap.Sandboxes {
		rows = append(rows, ui.Row{
			ui.PillAt(string(sb.State), widths[0]),
			sb.Name,
			sandboxInterface(sb.Interface),
		})
	}
	selected := m.cursor
	if !focused {
		selected = -1
	}
	body := ui.Table{Columns: cols, Rows: rows, Selected: selected, Cursor: true, Empty: "no sandboxes"}.View()
	return ui.Panel{Title: "Sandboxes", TitleRule: true, Body: body, Width: width, Height: height, Focused: focused}.View()
}

func (m sandboxesScreen) renderDetail(width, height int, inspect bool) string {
	sb := m.selected()
	if sb == nil {
		return ui.Panel{Body: ui.Muted("no sandbox selected"), Width: width, Height: height}.View()
	}
	var b strings.Builder
	b.WriteString(ui.Plain(fmt.Sprintf(
		"interface: %s · %s · %s · vCPU:%d  RAM:%dGi  disk:%dGi · bridge port: tcp/%d · gateway: %s",
		sandboxInterface(sb.Interface), sb.Image, sb.Region, sb.VCPUs, sb.RAMGi, sb.DiskGi, sb.BridgePort, sb.Gateway)))
	b.WriteString("\n")
	if strings.TrimSpace(sb.LastError) != "" {
		errW := width - 12
		if errW < 20 {
			errW = 20
		}
		b.WriteString(ui.Danger("error: "))
		b.WriteString(ui.Plain(ui.Truncate(sb.LastError, errW)))
		b.WriteString("\n")
	}

	var boundTasks []state.Task
	for _, t := range m.snap.Tasks {
		if t.SandboxID == sb.ID {
			boundTasks = append(boundTasks, t)
		}
	}
	var taskPills []string
	for i, t := range boundTasks {
		if i >= 3 {
			taskPills = append(taskPills, ui.Muted(
				fmt.Sprintf("+%d more", len(boundTasks)-3)))
			break
		}
		taskPills = append(taskPills, fmt.Sprintf("%s (%s)",
			t.RunID, ui.PlainPill(string(t.Status))))
	}
	if len(taskPills) > 0 {
		b.WriteString(ui.Muted("tasks: "))
		b.WriteString(strings.Join(taskPills, " · "))
		b.WriteString("\n")
	}
	if inspect {
		b.WriteString(ui.Separator(width - 4))
		b.WriteString("\n")
		b.WriteString(ui.PanelTitle("inspect"))
		b.WriteString("\n")
		b.WriteString(ui.Plain(fmt.Sprintf(
			"created:%s · state since:%s · openshell:%s",
			sb.CreatedAt.Format("2006-01-02 15:04:05Z07:00"),
			lastSeen(m.snap.Now, sb.StateEntered),
			orDash(sb.AgentVersion),
		)))
	}
	return ui.Panel{Title: "detail · " + sb.ID, Body: b.String(), Width: width, Height: height}.View()
}

func (m sandboxesScreen) selected() *state.Sandbox {
	if m.cursor >= len(m.snap.Sandboxes) {
		return nil
	}
	sb := m.snap.Sandboxes[m.cursor]
	return &sb
}

func (m sandboxesScreen) SelectedSandboxID() string {
	if sb := m.selected(); sb != nil {
		return sb.ID
	}
	return ""
}

func (m *sandboxesScreen) setToast(s string) {
	m.toast = s
	m.toastTS = time.Now()
}

func lastSeen(now, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(d.Hours()))
}

func orDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "—"
	}
	return value
}

func sandboxInterface(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "lite") {
		return "lite"
	}
	return "regular"
}

// editorArea is the focus region within the binding editor.
//
//	areaLeft  -1  cursor lives on the sandbox list (outside the editor)
//	areaVMs    0  the VM column for the selected sandbox
//
// The Roles column is never focusable: the CLI binds whole VMs (not
// individual roles), so all mutation happens from the VM list. The
// role checkboxes render as a status display of which capabilities
// the bound (or hovered) VM advertises.
type editorArea int

const (
	areaLeft editorArea = iota - 1
	areaVMs
)

// rolesOrdered pins the rendering order of the binding slots. It is
// intentionally fixed: every sandbox always exposes the same role slots,
// and empty slots render as "—".
var rolesOrdered = []state.BindingRole{
	state.RoleTerminal,
	state.RoleBrowser,
	state.RoleCUA,
}

// BindingEditorRuntimeAPI is the narrow surface the editor needs from the
// runtime. Writes are synchronous from the editor's perspective; the
// tick loop promotes pending → active shortly after.
type BindingEditorRuntimeAPI interface {
	Bind(sandboxID, vmID string, role state.BindingRole)
	Unbind(sandboxID, vmID string, role state.BindingRole)
}

// pendingReplace is the short-lived state between the first Enter/Space
// (that would replace an existing binding) and the second that confirms.
// CLI link is whole-VM, so the prompt is keyed on (from VM, to VM) for
// the selected sandbox.
type pendingReplace struct {
	active bool
	from   string
	to     string
}

// BindingEditor is the Sandboxes-tab sub-model that implements the
// sandbox-first binding workflow. SetSnapshot / SetSelectedSandbox push
// state in; Update consumes key events; View draws service slots and
// VMs and role checkboxes for the selected sandbox.
type BindingEditor struct {
	runtime BindingEditorRuntimeAPI

	snap        state.Snapshot
	selectedSbx string
	area        editorArea

	vmIdx int

	pending pendingReplace
	toast   string
	toastAt time.Time
}

// newBindingEditor constructs the editor in its neutral state — cursor
// outside the editor, no pending replace, no toast.
func newBindingEditor(runtime BindingEditorRuntimeAPI) BindingEditor {
	return BindingEditor{runtime: runtime, area: areaLeft}
}

// Focus moves focus from the sandbox list into the VM list. Called by the
// Sandboxes tab when the user presses Tab on the list. The Roles column
// is non-focusable, so this is the only entry point into the editor.
func (e *BindingEditor) Focus() {
	if e.selectedSbx == "" {
		return
	}
	e.area = areaVMs
	e.vmIdx = 0
}

// Blur returns focus to the sandbox list and clears any transient state.
func (e *BindingEditor) Blur() {
	e.area = areaLeft
	e.pending = pendingReplace{}
}

// InEditor reports whether the cursor currently lives inside the editor.
func (e BindingEditor) InEditor() bool { return e.area != areaLeft }

// SetSnapshot refreshes the cached state. Called from the parent tab
// whenever a SnapshotMsg arrives. Clamps the VM cursor if the list changed.
func (e *BindingEditor) SetSnapshot(s state.Snapshot) {
	e.snap = s
	if n := len(e.candidateVMs()); e.vmIdx >= n {
		if n == 0 {
			e.vmIdx = 0
		} else {
			e.vmIdx = n - 1
		}
	}
}

// SetSelectedSandbox switches which sandbox the editor operates on.
// Cursors are reset to the top of the VM list; any pending replace is
// discarded because it references the previous sandbox.
func (e *BindingEditor) SetSelectedSandbox(id string) {
	if e.selectedSbx != id {
		e.vmIdx = 0
		e.pending = pendingReplace{}
	}
	e.selectedSbx = id
}

// Update routes a key event. Non-KeyMsg events are ignored. When the
// cursor is outside the editor (`areaLeft`), only Tab-in is accepted
// via the parent tab calling Focus() — Update itself returns unchanged.
func (e BindingEditor) Update(msg tea.Msg) (BindingEditor, tea.Cmd) {
	km, ok := msg.(tea.KeyMsg)
	if !ok || !e.InEditor() {
		return e, nil
	}
	return e.updateVMs(km), nil
}

func (e BindingEditor) updateVMs(km tea.KeyMsg) BindingEditor {
	vms := e.candidateVMs()
	switch km.String() {
	case "up", "k":
		if e.vmIdx > 0 {
			e.vmIdx--
		}
		e.pending = pendingReplace{}
	case "down", "j":
		if e.vmIdx < len(vms)-1 {
			e.vmIdx++
		}
		e.pending = pendingReplace{}
	case "enter", " ", "space", "b":
		return e.toggleSelectedVMLink(false)
	case "r":
		return e.toggleSelectedVMLink(true)
	case "u", "backspace", "delete":
		return e.unlinkSelectedVMLink()
	case "tab", "shift+tab":
		e.Blur()
	case "esc":
		if e.pending.active {
			e.pending = pendingReplace{}
			e.setToast("replace canceled")
			return e
		}
		e.Blur()
	case "i":
		e.pending = pendingReplace{}
		if len(vms) > 0 {
			e.toastFromVM(vms[e.vmIdx].ID)
		}
	}
	return e
}

// ShortHelp returns the focus-aware footer hints. Only the VMs panel is
// focusable; the Roles panel is a read-only status view.
func (e BindingEditor) ShortHelp() []ui.KeyHint {
	if e.area != areaVMs {
		return nil
	}
	return []ui.KeyHint{
		ui.Hint("↑↓", "VM"),
		ui.Hint("⏎/b", "link"),
		ui.Hint("r", "replace"),
		ui.Hint("u", "unlink"),
		ui.Hint("i", "info"),
		ui.Hint("Esc", "back"),
	}
}

// vmAdvertisedRoles returns the binding roles a VM can satisfy. A VM with
// no advertised role cannot be linked because the CLI's whole-VM link
// would expand to an empty role set.
func (e BindingEditor) vmAdvertisedRoles(vm state.BYOVM) []state.BindingRole {
	roles := make([]state.BindingRole, 0, len(rolesOrdered))
	for _, role := range rolesOrdered {
		if cap := roleRequiresCap(role); cap == "" || vm.HasCap(cap) {
			roles = append(roles, role)
		}
	}
	return roles
}

// toggleSelectedVMLink links, unlinks, or replaces the sandbox↔VM link
// based on the highlighted VM. The CLI's `noca sandbox link` is
// whole-VM (no per-role granularity), so a single key affects every role
// the VM advertises.
func (e BindingEditor) toggleSelectedVMLink(forceReplace bool) BindingEditor {
	if e.selectedSbx == "" {
		return e
	}
	vm := e.selectedVM()
	if vm == nil {
		return e
	}
	advertised := e.vmAdvertisedRoles(*vm)
	if len(advertised) == 0 {
		e.setToast(fmt.Sprintf("%s advertises no compatible roles", vm.ID))
		e.pending = pendingReplace{}
		return e
	}

	bound := e.boundVMIDForSandbox()
	primary := advertised[0]
	switch {
	case bound == "":
		e.runtime.Bind(e.selectedSbx, vm.ID, primary)
		e.setToast(fmt.Sprintf("linked %s to %s", vm.ID, e.selectedSbx))
		e.pending = pendingReplace{}
	case bound == vm.ID:
		e.runtime.Unbind(e.selectedSbx, vm.ID, primary)
		e.setToast(fmt.Sprintf("unlinked %s from %s", vm.ID, e.selectedSbx))
		e.pending = pendingReplace{}
	case e.pending.active && e.pending.to == vm.ID:
		e.runtime.Bind(e.selectedSbx, vm.ID, primary)
		e.setToast(fmt.Sprintf("replaced %s with %s for %s", e.pending.from, vm.ID, e.selectedSbx))
		e.pending = pendingReplace{}
	case forceReplace:
		e.runtime.Bind(e.selectedSbx, vm.ID, primary)
		e.setToast(fmt.Sprintf("replaced %s with %s for %s", bound, vm.ID, e.selectedSbx))
		e.pending = pendingReplace{}
	default:
		e.pending = pendingReplace{active: true, from: bound, to: vm.ID}
		e.setToast(fmt.Sprintf("Replace %s with %s for %s? (⏎ confirm · r replace · Esc cancel)",
			bound, vm.ID, e.selectedSbx))
	}
	return e
}

func (e BindingEditor) unlinkSelectedVMLink() BindingEditor {
	if e.selectedSbx == "" {
		return e
	}
	vm := e.selectedVM()
	if vm == nil {
		return e
	}
	bound := e.boundVMIDForSandbox()
	if bound != vm.ID {
		e.setToast(fmt.Sprintf("%s is not linked to %s", vm.ID, e.selectedSbx))
		e.pending = pendingReplace{}
		return e
	}
	advertised := e.vmAdvertisedRoles(*vm)
	role := state.RoleTerminal
	if len(advertised) > 0 {
		role = advertised[0]
	}
	e.runtime.Unbind(e.selectedSbx, vm.ID, role)
	e.setToast(fmt.Sprintf("unlinked %s from %s", vm.ID, e.selectedSbx))
	e.pending = pendingReplace{}
	return e
}

// ---- lookups / helpers ----

// boundVMIDForSandbox returns the VM id currently linked to the selected
// sandbox, or "" if no link exists. The CLI keeps a single sandbox↔VM
// edge, so any binding row for the sandbox identifies the bound VM.
func (e BindingEditor) boundVMIDForSandbox() string {
	for _, b := range e.snap.Bindings {
		if b.SandboxID == e.selectedSbx {
			return b.VMID
		}
	}
	return ""
}

func (e BindingEditor) candidateVMs() []state.BYOVM {
	return append([]state.BYOVM{}, e.snap.BYOVMs...)
}

func (e BindingEditor) selectedVM() *state.BYOVM {
	vms := e.candidateVMs()
	if e.vmIdx < 0 || e.vmIdx >= len(vms) {
		return nil
	}
	vm := vms[e.vmIdx]
	return &vm
}

// roleRequiresCap maps a service role to the capability a VM must
// declare to be eligible.
func roleRequiresCap(role state.BindingRole) string {
	switch role {
	case state.RoleTerminal:
		return "terminal_use"
	case state.RoleBrowser:
		return "browser_use"
	case state.RoleCUA:
		return "computer_use"
	}
	return ""
}

func roleTagPlain(role state.BindingRole) string {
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

func (e *BindingEditor) setToast(s string) {
	e.toast = s
	e.toastAt = time.Now()
}

func (e *BindingEditor) toastFromVM(id string) {
	for _, vm := range e.snap.BYOVMs {
		if vm.ID == id {
			caps := "—"
			if len(vm.Caps) > 0 {
				caps = strings.Join(vm.Caps, ",")
			}
			e.setToast(fmt.Sprintf("%s · %s · capabilities=%s", vm.ID, vm.Host, caps))
			return
		}
	}
}

// ColumnWidths computes the sandbox, roles, and VM widths. Wide layouts render
// [Sandboxes] [VMs] [Roles this VM can satisfy]; narrower layouts stack roles
// under the VM pane.
func ColumnWidths(editorW int) (sbxW, rolesW, vmsW int) {
	wide := []ui.Track{
		{Frac: 0.30, Min: 42},
		{Frac: 0.44, Min: 60},
		{Frac: 0.26, Min: 40},
	}
	if ui.TracksFit(editorW, 1, wide...) {
		widths := ui.SplitColumns(editorW, wide...)
		return widths[0], widths[2], widths[1]
	}

	stacked := ui.SplitColumns(editorW,
		ui.Track{Frac: 0.42, Min: 32},
		ui.Track{Frac: 0.58, Min: 24},
	)
	return stacked[0], stacked[1], stacked[1]
}

// View draws VM candidates first, then the role checkboxes for the selected VM.
func (e BindingEditor) View(rolesW, vmsW, height int) string {
	if rolesW != vmsW {
		vmsPane := e.renderVMs(vmsW, height)
		rolesPane := e.renderRoleCheckboxes(rolesW, height)
		return ui.Columns{
			Panes: []ui.Pane{{Content: vmsPane, Width: vmsW}, {Content: rolesPane, Width: rolesW}},
			Width: rolesW + vmsW + 1,
			Gap:   1,
		}.View()
	}

	width := maxInt(rolesW, vmsW)
	heights := ui.SplitRows(height, ui.Track{Frac: 0.5, Min: 7}, ui.Track{Frac: 0.5, Min: 7})

	vmsPane := e.renderVMs(width, heights[0])
	rolesPane := e.renderRoleCheckboxes(width, heights[1])
	return ui.Stack(vmsPane, rolesPane)
}

func (e BindingEditor) renderVMs(width, height int) string {
	focused := e.area == areaVMs

	var b strings.Builder
	targetW, sshW, agentW, capsW := candidateColumnWidths(width)

	vms := e.candidateVMs()
	if len(vms) == 0 {
		b.WriteString(ui.Muted("(no VMs registered)"))
		b.WriteString("\n")
	}

	cols := []ui.Column{
		{Title: "target", Width: targetW},
		{Title: "ssh", Width: sshW},
		{Title: "agent", Width: agentW},
		{Title: "capabilities", Width: capsW},
	}
	rows := make([]ui.Row, 0, len(vms))
	for _, vm := range vms {
		rows = append(rows, ui.Row{
			e.vmCandidateLabel(vm),
			centerVisible(ui.StateIcon(string(vm.SSH)), sshW),
			centerVisible(ui.StateIcon(string(vm.Agent)), agentW),
			shortCaps(vm.Caps),
		})
	}
	if len(rows) > 0 {
		selected := e.vmIdx
		if !focused {
			selected = -1
		}
		b.WriteString(ui.Table{Columns: cols, Rows: rows, Selected: selected, Cursor: true}.View())
	}

	if e.pending.active {
		b.WriteString("\n")
		b.WriteString(ui.Accent(fmt.Sprintf(
			" » Replace %s → %s ?  (⏎ confirm · r replace · Esc cancel)",
			e.pending.from, e.pending.to)))
	} else if e.toast != "" && time.Since(e.toastAt) < 3*time.Second {
		b.WriteString("\n")
		b.WriteString(ui.Muted("  " + e.toast))
	}

	return ui.Panel{Title: "VMs", TitleRule: true, Body: b.String(), Width: width, Height: height, Focused: focused}.View()
}

// renderRoleCheckboxes draws the read-only "Roles this VM can satisfy"
// status panel. The CLI has no per-role binding op, so this column is
// never focusable; it just reflects which capabilities the highlighted
// VM advertises and whether the selected sandbox is currently linked
// to it.
func (e BindingEditor) renderRoleCheckboxes(width, height int) string {
	var b strings.Builder
	inner := ui.PanelInnerWidth(width)
	vm := e.selectedVM()
	title := "Roles this VM can satisfy"

	if vm == nil {
		b.WriteString(ui.Muted("(select a VM first)"))
		return ui.Panel{Title: clipVisible(title, inner-2), Body: b.String(), Width: width, Height: height, Focused: false}.View()
	}

	widths := ui.TableColumnWidths(width, true,
		ui.Track{Frac: 0.35, Min: 12, Max: 18},
		ui.Track{Frac: 0.65, Min: 18},
	)
	items := make([]ui.Checkbox, 0, len(rolesOrdered))
	for _, role := range rolesOrdered {
		items = append(items, e.roleCheckboxItem(*vm, role))
	}
	b.WriteString(ui.CheckboxList{
		Items:             items,
		Selected:          -1,
		Width:             width,
		Height:            height - 4,
		RoleColumnWidth:   widths[0],
		DetailColumnWidth: widths[1],
		Empty:             "no roles",
	}.View())

	return ui.Panel{Title: clipVisible(title, inner-2), TitleRule: true, Body: b.String(), Width: width, Height: height, Focused: false}.View()
}

func candidateColumnWidths(width int) (targetW, sshW, agentW, capsW int) {
	widths := ui.TableColumnWidths(width, true,
		ui.Track{Frac: 0.46, Min: 14, Max: 56},
		ui.Track{Frac: 0.08, Min: 3, Max: 5},
		ui.Track{Frac: 0.10, Min: 5, Max: 7},
		ui.Track{Frac: 0.36, Min: 8},
	)
	return widths[0], widths[1], widths[2], widths[3]
}

func clipVisible(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ui.Truncate(s, width)
}

func centerVisible(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ui.Width(s)
	if w >= width {
		return s
	}
	left := (width - w) / 2
	right := width - w - left
	return strings.Repeat(" ", left) + s + strings.Repeat(" ", right)
}

func (e BindingEditor) vmCandidateLabel(vm state.BYOVM) string {
	host := vm.Host
	if vm.Port > 0 {
		host = fmt.Sprintf("%s:%d", vm.Host, vm.Port)
	}
	if host == "" {
		host = "host?"
	}
	name := vm.ID
	if strings.TrimSpace(vm.Name) != "" && vm.Name != vm.ID {
		name = vm.Name
	}
	return name + " " + host
}

func (e BindingEditor) roleCheckboxItem(vm state.BYOVM, role state.BindingRole) ui.Checkbox {
	item := ui.Checkbox{
		ID:     string(role),
		Label:  roleTagPlain(role),
		State:  ui.Unchecked,
		Detail: ui.Muted("available"),
	}
	if cap := roleRequiresCap(role); cap != "" && !vm.HasCap(cap) {
		item.Disabled = true
		item.Detail = "requires " + friendlyCapability(cap)
		return item
	}
	switch bound := e.boundVMIDForSandbox(); {
	case bound == vm.ID:
		item.State = ui.Checked
		item.Detail = ui.Accent("bound to selected VM")
	case bound != "":
		item.State = ui.Indeterminate
		item.Detail = "bound to another VM"
	}
	return item
}

func shortCaps(caps []string) string {
	if len(caps) == 0 {
		return ui.Muted("—")
	}
	short := make([]string, 0, len(caps))
	for _, cap := range caps {
		switch cap {
		case "terminal_use":
			short = append(short, "terminal")
		case "browser_use":
			short = append(short, "browser")
		case "computer_use":
			short = append(short, "computer")
		default:
			short = append(short, cap)
		}
	}
	return strings.Join(short, " ")
}

func friendlyCapability(cap string) string {
	switch cap {
	case "terminal_use":
		return "terminal"
	case "browser_use":
		return "browser"
	case "computer_use":
		return "computer"
	default:
		return cap
	}
}

// NewProvisionForm returns a form for provisioning a new managed sandbox.
func NewProvisionForm() ui.Form {
	return ui.NewForm(
		"Provision Sandbox",
		sandboxCreateFields(),
	)
}

func sandboxCreateFields() []ui.Field {
	return []ui.Field{
		{Label: "Name (optional)", Key: "name", Placeholder: "lowercase, max 19 chars"},
	}
}

// NewEditForm returns the current end-to-end sandbox edit fields.
func NewEditForm(sb state.Sandbox) ui.Form {
	return ui.NewForm(
		"Edit Sandbox · "+sb.Name,
		[]ui.Field{
			{Label: "Parser", Key: "parser", Placeholder: "leave blank|on|off"},
		},
	)
}

func provisionRequestFromValues(vals map[string]string) state.SandboxCreateRequest {
	return state.SandboxCreateRequest{
		Name: vals["name"],
	}
}

func editRequestFromValues(vals map[string]string) state.SandboxEditRequest {
	return state.SandboxEditRequest{
		Parser: vals["parser"],
	}
}
