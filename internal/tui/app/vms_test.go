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

func TestVMRemoveConfirmationRendersPersistentPrompt(t *testing.T) {
	screen := newTestVMsScreen(testBYOVM("vm-a"))

	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if !screen.CapturesGlobalKeys() {
		t.Fatal("remove confirmation should capture global keys")
	}
	view := stripANSI(screen.renderDetail(100))
	if !strings.Contains(view, "Confirm remove vm-a?") {
		t.Fatalf("remove confirmation prompt missing:\n%s", view)
	}
}

func TestVMDetailShowsFullLastError(t *testing.T) {
	const tail = "TAIL_MARKER_VISIBLE"
	longError := strings.Repeat("backend failed while provisioning ", 8) + tail
	vm := testBYOVM("vm-a")
	vm.LastError = longError
	screen := newTestVMsScreen(vm)

	view := stripANSI(screen.renderDetail(72))
	if !strings.Contains(view, "error: ") {
		t.Fatalf("error prefix missing:\n%s", view)
	}
	if !strings.Contains(view, tail) {
		t.Fatalf("full VM error tail missing:\n%s", view)
	}
}

func TestVMDetailShowsActionableSSHAndAgentStatus(t *testing.T) {
	vm := testBYOVM("vm-a")
	vm.SSH = state.SSHUp
	vm.Agent = state.AgentInstalled
	screen := newTestVMsScreen(vm)

	view := stripANSI(screen.renderDetail(120))
	if !strings.Contains(view, "SSH: reachable | Agent: running") {
		t.Fatalf("detail should show actionable SSH and agent status:\n%s", view)
	}
	if !strings.Contains(view, "agent: VM-side helper process used by the CLI/TUI") {
		t.Fatalf("detail should explain what the agent is:\n%s", view)
	}
}

func TestVMDetailShowsDashboardURL(t *testing.T) {
	dashboardURL := "http://127.0.0.1:3847/?bootstrap=test"
	screen := newTestVMsScreen(testBYOVM("vm-a"))
	screen.snap.VMDashboardURL = dashboardURL

	view := stripANSI(screen.renderDetail(120))
	if !strings.Contains(view, "dashboard: "+dashboardURL) {
		t.Fatalf("dashboard URL missing from VM detail:\n%s", view)
	}
	if !strings.Contains(view, "press w to refresh") {
		t.Fatalf("dashboard refresh hint missing from VM detail:\n%s", view)
	}
}

func TestVMViewOnShortTerminalStillRendersTable(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})

	view := stripANSI(screen.View(100, 4))
	if !strings.Contains(view, "VM Targets") {
		t.Fatalf("short terminal view missing VM table:\n%s", view)
	}
}

func TestVMTableHeightClampsOnShortTerminal(t *testing.T) {
	if got := vmTableHeight(4); got != 3 {
		t.Fatalf("vmTableHeight(4) = %d, want minimum 3", got)
	}
	if got := vmTableHeight(18); got != 8 {
		t.Fatalf("vmTableHeight(18) = %d, want bodyHeight-10", got)
	}
}

func TestVMTableColumnsUseRenderedContentWidth(t *testing.T) {
	const width = 112
	rows := []vmTableRow{
		{
			name:     "doc-vm",
			access:   "ssh:22",
			ssh:      "reachable",
			agent:    "running",
			caps:     "computer · browser · terminal",
			lastSeen: "50h ago",
		},
		{
			name:     "vm-177947411",
			access:   "ssh:2222",
			ssh:      "reachable",
			agent:    "installing",
			caps:     "computer · browser · terminal",
			lastSeen: "48h ago",
		},
	}

	cols, widths := vmTableColumns(width, rows)
	if widths[0] != len("vm-177947411") {
		t.Fatalf("name width = %d, want longest rendered name width: %#v", widths[0], cols)
	}
	if widths[1] != len("ssh:2222") {
		t.Fatalf("access width = %d, want longest rendered access width: %#v", widths[1], cols)
	}
	if widths[4] != ui.Width("computer · browser · terminal") {
		t.Fatalf("capabilities width = %d, want rendered capabilities width: %#v", widths[4], cols)
	}
	if total := vmTableRenderedWidth(cols); total >= ui.PanelInnerWidth(width) {
		t.Fatalf("VM table width = %d, want content-sized table narrower than panel inner width %d: %#v", total, ui.PanelInnerWidth(width), cols)
	}
}

func TestVMTableRowsStayWithinTerminalWidth(t *testing.T) {
	const width = 112
	screen := newTestVMsScreen(
		state.BYOVM{
			ID: "doc-vm", Name: "doc-vm", Host: "192.0.2.11", Port: 22,
			User: "test-user", SSH: state.SSHUp, Agent: state.AgentInstalled,
			Caps: []string{"computer_use", "browser_use", "terminal_use"},
		},
		state.BYOVM{
			ID: "local-vm", Name: "local-vm", Host: "198.51.100.22", Port: 22,
			User: "local-user", SSH: state.SSHUnknown, Agent: state.AgentInstalling,
			Caps: []string{"computer_use", "browser_use", "terminal_use"},
		},
	)

	view := screen.renderTable(width, 8)
	plain := stripANSI(view)
	for _, secret := range []string{"192.0.2.11", "198.51.100.22", "test-user", "local-user"} {
		if strings.Contains(plain, secret) {
			t.Fatalf("VM table exposed sensitive target detail %q:\n%s", secret, plain)
		}
	}
	for i, line := range strings.Split(view, "\n") {
		if got := ui.Width(line); got > width {
			t.Fatalf("VM table line %d width = %d, want <= %d:\n%s", i, got, width, plain)
		}
	}
}

func TestVMTableColumnsShrinkLongContentToPanelWidth(t *testing.T) {
	const width = 72
	rows := []vmTableRow{{
		name:     "remote-windows-render-node-with-a-very-long-name",
		access:   "ssh:22222",
		ssh:      "unreachable",
		agent:    "installed (inactive)",
		caps:     "computer · browser · terminal · custom-long-capability",
		lastSeen: "12h ago",
	}}

	cols, _ := vmTableColumns(width, rows)
	if total := vmTableRenderedWidth(cols); total > ui.PanelInnerWidth(width) {
		t.Fatalf("VM table width = %d, want <= panel inner width %d: %#v", total, ui.PanelInnerWidth(width), cols)
	}
}

func vmTableRenderedWidth(cols []ui.Column) int {
	total := 2
	for i, col := range cols {
		total += col.Width
		if i > 0 {
			total++
		}
	}
	return total
}

func TestVMDetailDoesNotExposeAccessSecrets(t *testing.T) {
	vm := testBYOVM("vm-a")
	vm.KeyPath = "/Users/operator/.ssh/id_key"
	vm.Jump = "operator@jump.internal:22"
	screen := newTestVMsScreen(vm)

	view := stripANSI(screen.renderDetail(120))
	for _, secret := range []string{"192.0.2.10", "test-user", "/Users/operator", "operator@jump.internal"} {
		if strings.Contains(view, secret) {
			t.Fatalf("VM detail exposed sensitive target detail %q:\n%s", secret, view)
		}
	}
	if !strings.Contains(view, "access: ssh:22") || !strings.Contains(view, "key configured") || !strings.Contains(view, "jump configured") {
		t.Fatalf("VM detail should keep useful non-sensitive access status:\n%s", view)
	}
}

func TestVMAddFormTracksReturnedPendingVM(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})
	screen.form = newAddRemoteForm()
	screen.formMode = formModeAddRemote
	screen.hasForm = true

	for _, key := range []tea.KeyMsg{
		keyMsg("vm-new"),
		tabKey,
		keyMsg("10.0.0.5"),
		tabKey,
		tabKey,
		tabKey,
		keyMsg("secret"),
		tea.KeyMsg{Type: tea.KeyCtrlS},
	} {
		var cmd tea.Cmd
		screen, cmd = screen.Update(key)
		if cmd != nil {
			_ = cmd()
		}
	}

	if screen.pendingSelectVMID != "vm-new" {
		t.Fatalf("pendingSelectVMID = %q, want vm-new", screen.pendingSelectVMID)
	}
}

func TestVMAddChooserStartsWithKindOptions(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})

	screen, _ = screen.Update(keyMsg("a"))

	if screen.addStage != addStageKind {
		t.Fatalf("addStage = %q, want kind chooser after pressing a", screen.addStage)
	}
	view := stripANSI(screen.Overlay())
	for _, want := range []string{"Multipass", "Local desktop sandbox", "BYO", "Bring-Your-Own machine"} {
		if !strings.Contains(view, want) {
			t.Fatalf("kind chooser missing %q:\n%s", want, view)
		}
	}
}

func TestVMAddMultipassCreateCallsCreateVM(t *testing.T) {
	runtime := &recordingVMsRuntime{}
	screen := newVMsScreen(runtime)

	screen, _ = screen.Update(keyMsg("a"))
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEnter}) // pick Multipass
	if screen.addStage != addStageMultipass {
		t.Fatalf("addStage = %q, want multipass sub-chooser", screen.addStage)
	}
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEnter}) // pick Create new VM

	if !runtime.created {
		t.Fatal("selecting Multipass create should call CreateVM")
	}
	if runtime.addedReq != nil {
		t.Fatalf("Multipass create should not register a BYOVM, got %#v", runtime.addedReq)
	}
	if screen.addStage != addStageNone {
		t.Fatalf("addStage = %q, want chooser closed after create", screen.addStage)
	}
}

func TestVMAddMultipassImportOpensLocalForm(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})

	screen, _ = screen.Update(keyMsg("a"))
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEnter}) // Multipass
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyDown})  // Import existing VM
	screen, cmd := screen.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		_ = cmd()
	}

	if !screen.hasForm || screen.formMode != formModeAddLocal {
		t.Fatalf("import existing should open the add-local form, got hasForm=%v mode=%q", screen.hasForm, screen.formMode)
	}
	if screen.addStage != addStageNone {
		t.Fatalf("addStage = %q, want chooser closed after opening form", screen.addStage)
	}
}

func TestVMAddBYOOpensRemoteForm(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})

	screen, _ = screen.Update(keyMsg("a"))
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyDown}) // move to BYO
	screen, cmd := screen.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		_ = cmd()
	}

	if !screen.hasForm || screen.formMode != formModeAddRemote {
		t.Fatalf("BYO should open the remote SSH form, got hasForm=%v mode=%q", screen.hasForm, screen.formMode)
	}
	if screen.addStage != addStageNone {
		t.Fatalf("addStage = %q, want chooser closed after opening form", screen.addStage)
	}
}

func TestVMAddMultipassEscReturnsToKind(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})

	screen, _ = screen.Update(keyMsg("a"))
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEnter}) // Multipass
	if screen.addStage != addStageMultipass {
		t.Fatalf("addStage = %q, want multipass sub-chooser", screen.addStage)
	}

	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if screen.addStage != addStageKind {
		t.Fatalf("esc from multipass sub-chooser should go back to kind, got %q", screen.addStage)
	}

	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if screen.addStage != addStageNone {
		t.Fatalf("esc from kind chooser should cancel, got %q", screen.addStage)
	}
}

func TestVMSetSnapshotSelectsPendingAddTarget(t *testing.T) {
	screen := newVMsScreen(&fakeVMsRuntime{})
	screen.SetSnapshot(state.Snapshot{
		BYOVMs: []state.BYOVM{
			{ID: "vm-old", Name: "vm-old"},
			{ID: "vm-other", Name: "vm-other"},
		},
	})
	screen.pendingSelectVMID = "vm-pending"

	screen.SetSnapshot(state.Snapshot{
		BYOVMs: []state.BYOVM{
			{ID: "vm-old", Name: "vm-old"},
			{ID: "vm-other", Name: "vm-other"},
			{ID: "vm-pending", Name: "vm-new", LastError: "ssh validate failed"},
		},
	})

	if got := screen.SelectedVMID(); got != "vm-pending" {
		t.Fatalf("SelectedVMID() = %q, want vm-pending", got)
	}
	if screen.pendingSelectVMID != "" {
		t.Fatalf("pendingSelectVMID should clear after selection, got %q", screen.pendingSelectVMID)
	}
}

func TestVMPendingFailedAddDoesNotRunRegistryActions(t *testing.T) {
	runtime := &recordingVMsRuntime{}
	screen := newVMsScreen(runtime)
	screen.SetSnapshot(vmSnapshot(state.BYOVM{
		ID: "byovm-pending-0e2b", Name: "z590", Host: "10.0.0.5", Port: 22,
		SSH: state.SSHDown, Agent: state.AgentFailed, LastError: "ssh authentication failed",
	}))

	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})

	if runtime.testedVM != "" {
		t.Fatalf("pending failed VM should not be sent to vm test, got %q", runtime.testedVM)
	}
	if !strings.Contains(screen.toast, "z590 was not registered") {
		t.Fatalf("toast = %q, want pending registration guidance", screen.toast)
	}
}

func TestVMPendingFailedAddRemoveDismissesLocalRow(t *testing.T) {
	runtime := &recordingVMsRuntime{}
	screen := newVMsScreen(runtime)
	screen.SetSnapshot(vmSnapshot(state.BYOVM{
		ID: "byovm-pending-0e2b", Name: "z590", Host: "10.0.0.5", Port: 22,
		SSH: state.SSHDown, Agent: state.AgentFailed, LastError: "ssh authentication failed",
	}))

	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if runtime.removedVM != "" {
		t.Fatalf("pending failed VM should not call registry remove, got %q", runtime.removedVM)
	}
	if runtime.dismissedVM != "byovm-pending-0e2b" {
		t.Fatalf("dismissedVM = %q, want pending VM id", runtime.dismissedVM)
	}
	if !strings.Contains(screen.toast, "removed failed VM z590") {
		t.Fatalf("toast = %q, want local remove confirmation", screen.toast)
	}
}

func newTestVMsScreen(vms ...state.BYOVM) vmsScreen {
	screen := newVMsScreen(&fakeVMsRuntime{})
	screen.SetSnapshot(vmSnapshot(vms...))
	return screen
}

func vmSnapshot(vms ...state.BYOVM) state.Snapshot {
	return state.Snapshot{
		Now:    time.Date(2026, 5, 20, 10, 0, 0, 0, time.UTC),
		BYOVMs: vms,
	}
}

func testBYOVM(id string) state.BYOVM {
	return state.BYOVM{ID: id, Name: id, Host: "192.0.2.10", Port: 22, User: "test-user"}
}

type fakeVMsRuntime struct{}

func (fakeVMsRuntime) AddBYOVM(state.VMAddRequest) string    { return "vm-new" }
func (fakeVMsRuntime) CreateVM(state.VMCreateRequest) string { return "vm-new" }
func (fakeVMsRuntime) TestBYOVM(string)                      {}
func (fakeVMsRuntime) DownVM(string)                         {}
func (fakeVMsRuntime) ListVMs()                              {}
func (fakeVMsRuntime) RemoveVM(string)                       {}
func (fakeVMsRuntime) DismissVM(string)                      {}
func (fakeVMsRuntime) OpenVMDashboard()                      {}

type recordingVMsRuntime struct {
	testedVM    string
	removedVM   string
	dismissedVM string
	created     bool
	addedReq    *state.VMAddRequest
}

func (r *recordingVMsRuntime) AddBYOVM(req state.VMAddRequest) string {
	r.addedReq = &req
	return "vm-new"
}
func (r *recordingVMsRuntime) CreateVM(state.VMCreateRequest) string {
	r.created = true
	return "vm-new"
}
func (r *recordingVMsRuntime) TestBYOVM(id string) { r.testedVM = id }
func (r *recordingVMsRuntime) DownVM(string)       {}
func (r *recordingVMsRuntime) ListVMs()            {}
func (r *recordingVMsRuntime) RemoveVM(id string)  { r.removedVM = id }
func (r *recordingVMsRuntime) DismissVM(id string) { r.dismissedVM = id }
func (r *recordingVMsRuntime) OpenVMDashboard()    {}
