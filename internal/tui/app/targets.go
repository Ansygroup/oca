// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

const (
	targetSourceExisting = "existing"
	targetSourceNew      = "new"

	// targetComputeMultipass provisions a fresh local Multipass VM (the
	// "Multipass" kind: a local desktop sandbox). targetComputeBYOVM registers
	// a bring-your-own machine reached over SSH (the "BYO" kind).
	targetComputeMultipass = "multipass"
	targetComputeBYOVM     = "byovm"

	targetActionUnlink         = "unlink"
	targetActionDestroySandbox = "destroy_sandbox"
	targetActionDestroyVM      = "destroy_vm"
	targetActionDestroyBoth    = "destroy_both"
	chooseExistingSandbox      = "choose an existing sandbox"
	targetMessagePrefix        = "target "
	targetRuntimeUnavailable   = "target runtime unavailable"
)

type targetPair struct {
	SandboxID string
	VMID      string
}

func targetCreateFields() []ui.Field {
	return []ui.Field{
		{Label: "Sandbox source", Key: "sandbox_source", Options: []string{targetSourceExisting, targetSourceNew}},
		{Label: "Sandbox", Key: "sandbox", Placeholder: "unlinked sandbox id"},
		{Label: "New sandbox name", Key: "new_sandbox", Placeholder: "optional"},
		{Label: "Compute source", Key: "compute_source", Options: []string{targetSourceExisting, targetComputeMultipass, targetComputeBYOVM}},
		{Label: "VM", Key: "vm", Placeholder: "unlinked vm/byovm name"},
		{Label: "New VM/BYOVM name", Key: "new_vm", Placeholder: "optional"},
		{Label: "BYOVM SSH target", Key: "byovm", Placeholder: "user@host (optional)"},
		{Label: "BYOVM password", Key: "byovm_password", Placeholder: "required when adding BYOVM", Sensitive: true},
	}
}

func targetDestroyFields() []ui.Field {
	return []ui.Field{
		{Label: "Action", Key: "action", Options: []string{targetActionUnlink, targetActionDestroySandbox, targetActionDestroyVM, targetActionDestroyBoth}},
		{Label: "Sandbox", Key: "sandbox", Placeholder: sandboxIDPlaceholder, Required: true},
		{Label: "VM", Key: "vm", Placeholder: "vm/byovm name"},
	}
}

func targetEditFields() []ui.Field {
	return []ui.Field{
		{Label: "Current sandbox", Key: "sandbox", Placeholder: sandboxIDPlaceholder, Required: true},
		{Label: "Current VM", Key: "vm", Placeholder: "vm/byovm name"},
		{Label: "New sandbox source", Key: "new_sandbox_source", Options: []string{targetSourceExisting, targetSourceNew}},
		{Label: "New sandbox", Key: "new_sandbox", Placeholder: "sandbox id or optional new name"},
		{Label: "New compute source", Key: "new_compute_source", Options: []string{targetSourceExisting, targetComputeMultipass, targetComputeBYOVM}},
		{Label: "New VM/BYOVM name", Key: "new_vm", Placeholder: "vm/byovm name or optional new name"},
		{Label: "BYOVM SSH target", Key: "byovm", Placeholder: "user@host (when adding BYOVM)"},
		{Label: "BYOVM password", Key: "byovm_password", Placeholder: "required when adding BYOVM", Sensitive: true},
	}
}

func (m Model) commandFormCard() string {
	switch m.commandID {
	case targetCreateCommandID:
		return m.targetCreateFormCard()
	case "target.edit":
		return m.targetEditFormCard()
	}
	return ui.NewModalForm(m.commandForm, ui.WithModalFormWidth(72)).Card()
}

func (m Model) targetCreateFormCard() string {
	return m.targetTwoColumnFormCard("Target Create",
		"Sandbox", []string{"sandbox_source", "sandbox", "new_sandbox"},
		"VM / BYOVM", []string{"compute_source", "vm", "new_vm", "byovm", "byovm_password"},
	)
}

func (m Model) targetEditFormCard() string {
	return m.targetTwoColumnFormCard("Target Edit",
		"Sandbox", []string{"sandbox", "new_sandbox_source", "new_sandbox"},
		"VM / BYOVM", []string{"vm", "new_compute_source", "new_vm", "byovm", "byovm_password"},
	)
}

func (m Model) targetTwoColumnFormCard(title, leftTitle string, leftKeys []string, rightTitle string, rightKeys []string) string {
	const width = 96
	inner := width - 4
	cols := ui.SplitColumns(inner, ui.Track{Frac: 0.50, Min: 38}, ui.Track{Frac: 0.50, Min: 38})
	left := targetFormSection(leftTitle, m.commandForm.FieldsView(cols[0]-4, leftKeys...), cols[0])
	right := targetFormSection(rightTitle, m.commandForm.FieldsView(cols[1]-4, rightKeys...), cols[1])
	body := strings.Join([]string{
		ui.PanelTitle(title),
		ui.Columns{
			Panes: []ui.Pane{
				{Content: left, Width: cols[0]},
				{Content: right, Width: cols[1]},
			},
			Width: inner,
			Gap:   1,
		}.View(),
		m.commandForm.FooterView(),
	}, "\n")
	return ui.Overlay(width, body)
}

func targetFormSection(title, body string, width int) string {
	var b strings.Builder
	b.WriteString(ui.PanelTitle(title))
	b.WriteString("\n")
	b.WriteString(ui.Separator(maxInt(1, width-2)))
	if strings.TrimSpace(body) != "" {
		b.WriteString("\n")
		b.WriteString(body)
	}
	return b.String()
}

func (m Model) applyDynamicCommandFields(id string, fields []ui.Field) {
	if id != targetCreateCommandID {
		return
	}
	sandboxes := m.unlinkedSandboxOptions()
	vms := m.unlinkedVMOptions()
	for i := range fields {
		switch fields[i].Key {
		case "sandbox_source":
			fields[i].Options = targetSandboxSourceOptions(len(sandboxes) > 0)
		case "sandbox":
			fields[i].Options = sandboxes
		case "compute_source":
			fields[i].Options = targetComputeSourceOptions(len(vms) > 0)
		case "vm":
			fields[i].Options = vms
		}
	}
}

func targetSandboxSourceOptions(hasExisting bool) []string {
	if hasExisting {
		return []string{targetSourceExisting, targetSourceNew}
	}
	return []string{targetSourceNew}
}

func targetComputeSourceOptions(hasExisting bool) []string {
	if hasExisting {
		return []string{targetSourceExisting, targetComputeMultipass, targetComputeBYOVM}
	}
	return []string{targetComputeMultipass, targetComputeBYOVM}
}

func (m Model) unlinkedSandboxOptions() []string {
	out := []string{}
	for _, sandbox := range m.snap.Sandboxes {
		if m.sandboxLinked(sandbox.ID) {
			continue
		}
		out = append(out, orDefault(sandbox.Name, sandbox.ID))
	}
	return out
}

func (m Model) unlinkedVMOptions() []string {
	out := []string{}
	for _, vm := range m.snap.BYOVMs {
		if m.vmLinked(vm.ID) {
			continue
		}
		out = append(out, orDefault(vm.Name, vm.ID))
	}
	return out
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (m Model) handleTargetCreate(vals map[string]string) Model {
	if m.runtime == nil {
		return m.toastOnly(targetRuntimeUnavailable)
	}

	if err := m.validateTargetSandbox(vals, "sandbox_source", "sandbox", ""); err != "" {
		return m.toastOnly(err)
	}
	if err := m.validateTargetCompute(vals, "compute_source", "vm", "byovm", "byovm_password", ""); err != "" {
		return m.toastOnly(err)
	}
	sandboxID, sandboxActions, err := m.resolveTargetSandbox(vals, "sandbox_source", "sandbox", "new_sandbox", "")
	if err != "" {
		return m.toastOnly(err)
	}
	vmID, computeActions, err := m.resolveTargetCompute(vals, "compute_source", "vm", "new_vm", "byovm", "byovm_password", "")
	if err != "" {
		return m.toastOnly(err)
	}
	if sandboxID == "" || vmID == "" {
		return m.toastOnly("target create could not start")
	}
	m.runtime.LinkWhenReady(sandboxID, vmID, state.RoleTerminal)
	m.activeTargetSbx = sandboxID
	m.activeTargetVM = vmID
	actions := append(append([]string{}, sandboxActions...), computeActions...)
	actions = append(actions, "link")
	return m.toastOnly(targetMessagePrefix + strings.Join(actions, " + ") + requestedSuffix)
}

func (m Model) handleTargetDestroy(vals map[string]string) Model {
	if m.runtime == nil {
		return m.toastOnly(targetRuntimeUnavailable)
	}

	action := targetValue(vals["action"], targetActionUnlink)
	sandboxID, ok := m.lookupSandboxID(vals["sandbox"])
	if !ok {
		return m.toastOnly(chooseExistingSandbox)
	}
	linkedVM := m.boundVMIDForSandbox(sandboxID)
	vmID := strings.TrimSpace(vals["vm"])
	if vmID == "" {
		vmID = linkedVM
	} else if id, ok := m.lookupVMID(vmID); ok {
		vmID = id
	}

	unlink := func() bool {
		if linkedVM == "" {
			return false
		}
		m.runtime.Unbind(sandboxID, linkedVM, state.RoleTerminal)
		return true
	}

	switch action {
	case targetActionUnlink:
		if !unlink() {
			return m.toastOnly("target unlink needs a linked VM")
		}
	case targetActionDestroyBoth:
		unlink()
		m.runtime.DestroySandbox(sandboxID)
		if vmID != "" {
			m.runtime.DownVM(vmID)
		}
	case targetActionDestroySandbox:
		unlink()
		m.runtime.DestroySandbox(sandboxID)
	case targetActionDestroyVM:
		if vmID == "" {
			return m.toastOnly("target destroy VM needs a VM")
		}
		unlink()
		m.runtime.DownVM(vmID)
	default:
		return m.toastOnly("unknown target destroy action: " + action)
	}
	return m.toastOnly(targetMessagePrefix + action + requestedSuffix)
}

func (m Model) handleTargetEdit(vals map[string]string) Model {
	if m.runtime == nil {
		return m.toastOnly(targetRuntimeUnavailable)
	}

	oldSandbox, ok := m.lookupSandboxID(vals["sandbox"])
	if !ok {
		return m.toastOnly("choose an existing current sandbox")
	}
	oldVM := strings.TrimSpace(vals["vm"])
	if oldVM == "" {
		oldVM = m.boundVMIDForSandbox(oldSandbox)
	} else if id, ok := m.lookupVMID(oldVM); ok {
		oldVM = id
	}
	if oldVM == "" {
		return m.toastOnly("target edit needs a linked current VM")
	}

	if err := m.validateTargetSandbox(vals, "new_sandbox_source", "new_sandbox", oldSandbox); err != "" {
		return m.toastOnly(err)
	}
	if err := m.validateTargetCompute(vals, "new_compute_source", "new_vm", "byovm", "byovm_password", oldVM); err != "" {
		return m.toastOnly(err)
	}
	newSandbox, sandboxActions, err := m.resolveTargetSandbox(vals, "new_sandbox_source", "new_sandbox", "new_sandbox", oldSandbox)
	if err != "" {
		return m.toastOnly(err)
	}
	newVM, computeActions, err := m.resolveTargetCompute(vals, "new_compute_source", "new_vm", "new_vm", "byovm", "byovm_password", oldVM)
	if err != "" {
		return m.toastOnly(err)
	}
	if newSandbox == "" || newVM == "" {
		return m.toastOnly("target edit could not start")
	}

	actions := append(append([]string{}, sandboxActions...), computeActions...)
	if oldSandbox != newSandbox || oldVM != newVM {
		m.runtime.Unbind(oldSandbox, oldVM, state.RoleTerminal)
		actions = append(actions, "unlink old")
	}
	m.runtime.Bind(newSandbox, newVM, state.RoleTerminal)
	actions = append(actions, "link")
	if len(actions) == 1 {
		return m.toastOnly(fmt.Sprintf("target link %s/%s requested", newSandbox, newVM))
	}
	return m.toastOnly(targetMessagePrefix + strings.Join(actions, " + ") + requestedSuffix)
}

func (m Model) boundVMIDForSandbox(sandboxID string) string {
	if id, ok := m.lookupSandboxID(sandboxID); ok {
		sandboxID = id
	}
	for _, binding := range m.snap.Bindings {
		if binding.SandboxID == sandboxID && binding.VMID != "" {
			return binding.VMID
		}
	}
	return ""
}

func (m Model) applyTargetCommandDefaults(id string, values map[string]string) {
	switch id {
	case targetCreateCommandID:
		setTargetDefault(values, "sandbox_source", targetSourceForExisting(values["sandbox"]))
		setTargetDefault(values, "compute_source", targetComputeSourceForExisting(values["vm"]))
	case "target.destroy":
		setTargetDefault(values, "action", targetActionUnlink)
	case "target.edit":
		setTargetDefault(values, "new_sandbox_source", targetSourceExisting)
		setTargetDefault(values, "new_compute_source", targetSourceExisting)
	}
}

func setTargetDefault(values map[string]string, key, value string) {
	if strings.TrimSpace(values[key]) == "" {
		values[key] = value
	}
}

func targetSourceForExisting(value string) string {
	if strings.TrimSpace(value) == "" {
		return targetSourceNew
	}
	return targetSourceExisting
}

func targetComputeSourceForExisting(value string) string {
	if strings.TrimSpace(value) == "" {
		return targetComputeMultipass
	}
	return targetSourceExisting
}

func (m Model) validateTargetSandbox(vals map[string]string, sourceKey, existingKey, allowedLinked string) string {
	source := targetValue(vals[sourceKey], targetSourceExisting)
	switch source {
	case targetSourceExisting:
		id, ok := m.lookupSandboxID(vals[existingKey])
		if !ok {
			return chooseExistingSandbox
		}
		if id != allowedLinked && m.sandboxLinked(id) {
			return "sandbox is already linked"
		}
		return ""
	case targetSourceNew:
		return ""
	default:
		return "unknown sandbox source: " + source
	}
}

func (m Model) validateTargetCompute(vals map[string]string, sourceKey, existingKey, byovmKey, passwordKey, allowedLinked string) string {
	source := targetValue(vals[sourceKey], targetSourceExisting)
	switch source {
	case targetSourceExisting:
		id, ok := m.lookupVMID(vals[existingKey])
		if !ok {
			return "choose an existing VM"
		}
		if id != allowedLinked && m.vmLinked(id) {
			return "VM is already linked"
		}
		return ""
	case targetComputeMultipass:
		return ""
	case targetComputeBYOVM:
		if strings.TrimSpace(vals[byovmKey]) == "" {
			return "BYOVM SSH target is required"
		}
		if strings.TrimSpace(vals[passwordKey]) == "" {
			return "BYOVM password is required"
		}
		return ""
	default:
		return "unknown compute source: " + source
	}
}

func (m Model) resolveTargetSandbox(vals map[string]string, sourceKey, existingKey, newKey, allowedLinked string) (string, []string, string) {
	source := targetValue(vals[sourceKey], targetSourceExisting)
	switch source {
	case targetSourceExisting:
		id, ok := m.lookupSandboxID(vals[existingKey])
		if !ok {
			return "", nil, chooseExistingSandbox
		}
		if id != allowedLinked && m.sandboxLinked(id) {
			return "", nil, "sandbox is already linked"
		}
		return id, nil, ""
	case targetSourceNew:
		req := provisionRequestFromValues(vals)
		req.Name = strings.TrimSpace(vals[newKey])
		if req.Name == allowedLinked {
			req.Name = ""
		}
		req.BYOVM = ""
		id := m.runtime.ProvisionSandboxWithOptions(req)
		if id == "" {
			return "", nil, "sandbox create could not start"
		}
		return id, []string{"sandbox create"}, ""
	default:
		return "", nil, "unknown sandbox source: " + source
	}
}

func (m Model) resolveTargetCompute(vals map[string]string, sourceKey, existingKey, nameKey, byovmKey, passwordKey, allowedLinked string) (string, []string, string) {
	source := targetValue(vals[sourceKey], targetSourceExisting)
	switch source {
	case targetSourceExisting:
		return m.resolveExistingTargetCompute(vals[existingKey], allowedLinked)
	case targetComputeMultipass:
		return m.createMultipassTarget(vals[nameKey], allowedLinked)
	case targetComputeBYOVM:
		return m.addBYOVMTarget(vals, nameKey, byovmKey, passwordKey, allowedLinked)
	default:
		return "", nil, "unknown compute source: " + source
	}
}

func (m Model) resolveExistingTargetCompute(value, allowedLinked string) (string, []string, string) {
	id, ok := m.lookupVMID(value)
	if !ok {
		return "", nil, "choose an existing VM"
	}
	if id != allowedLinked && m.vmLinked(id) {
		return "", nil, "VM is already linked"
	}
	return id, nil, ""
}

func (m Model) createMultipassTarget(value, allowedLinked string) (string, []string, string) {
	name := strings.TrimSpace(value)
	if name == allowedLinked {
		name = ""
	}
	id := m.runtime.CreateVM(state.VMCreateRequest{Name: name})
	if id == "" {
		return "", nil, "VM create could not start"
	}
	return id, []string{"vm create"}, ""
}

func (m Model) addBYOVMTarget(vals map[string]string, nameKey, byovmKey, passwordKey, allowedLinked string) (string, []string, string) {
	target := strings.TrimSpace(vals[byovmKey])
	if target == "" {
		return "", nil, "BYOVM SSH target is required"
	}
	if strings.TrimSpace(vals[passwordKey]) == "" {
		return "", nil, "BYOVM password is required"
	}
	name, user, host := splitBYOVMTarget(target)
	if preferred := strings.TrimSpace(vals[nameKey]); preferred != "" {
		name = preferred
	}
	if name == allowedLinked {
		name = ""
	}
	id := m.runtime.AddBYOVM(state.VMAddRequest{Kind: "byovm", Name: name, Host: host, Port: 22, User: user, Password: vals[passwordKey], OS: defaultUbuntuOS})
	if id == "" {
		return "", nil, "BYOVM add could not start"
	}
	return id, []string{"byovm add"}, ""
}

func targetValue(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

func (m Model) lookupSandboxID(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	for _, sandbox := range m.snap.Sandboxes {
		if sandbox.ID == raw || sandbox.Name == raw {
			return sandbox.ID, true
		}
	}
	return raw, false
}

func (m Model) lookupVMID(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	for _, vm := range m.snap.BYOVMs {
		if vm.ID == raw || vm.Name == raw {
			return vm.ID, true
		}
	}
	return raw, false
}

func (m Model) sandboxLinked(id string) bool {
	id, _ = m.lookupSandboxID(id)
	for _, binding := range m.snap.Bindings {
		if binding.SandboxID == id {
			return true
		}
	}
	return false
}

func (m Model) vmLinked(id string) bool {
	id, _ = m.lookupVMID(id)
	for _, binding := range m.snap.Bindings {
		if binding.VMID == id {
			return true
		}
	}
	return false
}

func (m Model) targetPairs() []targetPair {
	pairs := make([]targetPair, 0, len(m.snap.Bindings))
	seen := map[string]bool{}
	for _, binding := range m.snap.Bindings {
		if binding.SandboxID == "" || binding.VMID == "" {
			continue
		}
		key := binding.SandboxID + "\x00" + binding.VMID
		if seen[key] {
			continue
		}
		seen[key] = true
		pairs = append(pairs, targetPair{SandboxID: binding.SandboxID, VMID: binding.VMID})
	}
	return pairs
}

func (m Model) targetPairExists(pair targetPair) bool {
	return m.targetPairIndex(pair) >= 0
}

func (m Model) targetPairIndex(pair targetPair) int {
	if pair.SandboxID == "" || pair.VMID == "" {
		return -1
	}
	for i, candidate := range m.targetPairs() {
		if candidate.SandboxID == pair.SandboxID && candidate.VMID == pair.VMID {
			return i
		}
	}
	return -1
}

func (m Model) targetPairForSandbox(sandboxID string) targetPair {
	if id, ok := m.lookupSandboxID(sandboxID); ok {
		sandboxID = id
	}
	for _, pair := range m.targetPairs() {
		if pair.SandboxID == sandboxID {
			return pair
		}
	}
	return targetPair{}
}

func (m Model) selectedTargetPair() targetPair {
	active := targetPair{SandboxID: strings.TrimSpace(m.activeTargetSbx), VMID: strings.TrimSpace(m.activeTargetVM)}
	if m.targetPairExists(active) {
		return active
	}
	for _, candidate := range []string{m.snap.DefaultSbx, m.sandboxes.SelectedSandboxID()} {
		if pair := m.targetPairForSandbox(candidate); pair.SandboxID != "" {
			return pair
		}
	}
	pairs := m.targetPairs()
	if len(pairs) > 0 {
		return pairs[0]
	}
	return targetPair{}
}

func (m *Model) normalizeActiveTarget() {
	pair := m.selectedTargetPair()
	m.activeTargetSbx = pair.SandboxID
	m.activeTargetVM = pair.VMID
}

func (m Model) selectTarget(sandboxID, vmID string) Model {
	pair := targetPair{SandboxID: strings.TrimSpace(sandboxID), VMID: strings.TrimSpace(vmID)}
	if !m.targetPairExists(pair) {
		m.normalizeActiveTarget()
		return m.toastOnly("target no longer available")
	}
	m.activeTargetSbx = pair.SandboxID
	m.activeTargetVM = pair.VMID
	if m.simplePathIsTargetSelect() {
		m.simpleRow = m.targetPairIndex(pair) + 1
	}
	return m.toastOnly("target selected " + m.targetPairLabel(pair))
}

func (m Model) openTargetSelect() Model {
	m.normalizeActiveTarget()
	m.simpleMode = true
	m.simplePath = []string{"manage", "target", "select"}
	m.simpleRow = maxInt(1, m.targetPairIndex(m.selectedTargetPair())+1)
	if len(m.targetPairs()) == 0 {
		m.simpleRow = 1
	}
	return m
}

func (m Model) simplePathIsTargetSelect() bool {
	return len(m.simplePath) == 3 &&
		m.simplePath[0] == "manage" &&
		m.simplePath[1] == "target" &&
		m.simplePath[2] == "select"
}

func (m Model) simpleTargetSelectEntries() []simpleListEntry {
	entries := []simpleListEntry{{Label: "..", IsBack: true}}
	pairs := m.targetPairs()
	if len(pairs) == 0 {
		return append(entries, simpleListEntry{Label: "no linked targets", Detail: "create first"})
	}
	for _, pair := range pairs {
		detail := m.targetPairStatus(pair)
		if m.targetPairExists(targetPair{SandboxID: m.activeTargetSbx, VMID: m.activeTargetVM}) &&
			pair.SandboxID == m.activeTargetSbx && pair.VMID == m.activeTargetVM {
			detail = "active"
		}
		entries = append(entries, simpleListEntry{
			Label:     m.targetPairLabel(pair),
			Detail:    detail,
			IsTarget:  true,
			SandboxID: pair.SandboxID,
			VMID:      pair.VMID,
		})
	}
	return entries
}

func (m Model) selectedTargetSandboxID() string {
	return m.selectedTargetPair().SandboxID
}

func (m Model) selectedTargetVMID() string {
	return m.selectedTargetPair().VMID
}

func (m Model) headerTargetLabel() string {
	pair := m.selectedTargetPair()
	if pair.SandboxID == "" || pair.VMID == "" {
		return "none"
	}
	return m.targetPairLabel(pair)
}

func targetLine(label, value string, width int) string {
	return ui.Truncate(label+": "+value, maxInt(1, width))
}

func (m Model) targetPairLabel(pair targetPair) string {
	if pair.SandboxID == "" || pair.VMID == "" {
		return "none"
	}
	return m.sandboxName(pair.SandboxID) + " -> " + m.vmName(pair.VMID)
}

func (m Model) targetPairStatus(pair targetPair) string {
	status := m.bindingStatusDisplay(pair.SandboxID, pair.VMID)
	if status != string(state.BindingActive) {
		return status
	}
	sandboxState := m.sandboxState(pair.SandboxID)
	switch sandboxState {
	case "", state.SandboxReady:
	default:
		return string(sandboxState)
	}
	ssh := m.vmSSHState(pair.VMID)
	switch ssh {
	case "", state.SSHUp:
		return "ready"
	case state.SSHTesting:
		return "checking"
	case state.SSHDown:
		return "compute?"
	default:
		return "unknown"
	}
}

func (m Model) sandboxName(id string) string {
	for _, sandbox := range m.snap.Sandboxes {
		if sandbox.ID == id {
			return orDefault(sandbox.Name, sandbox.ID)
		}
	}
	return id
}

func (m Model) sandboxInterface(id string) string {
	for _, sandbox := range m.snap.Sandboxes {
		if sandbox.ID == id {
			return sandboxInterface(sandbox.Interface)
		}
	}
	return "regular"
}

func (m Model) vmName(id string) string {
	for _, vm := range m.snap.BYOVMs {
		if vm.ID == id {
			return orDefault(vm.Name, vm.ID)
		}
	}
	return id
}

func (m Model) sandboxState(id string) state.SandboxState {
	for _, sandbox := range m.snap.Sandboxes {
		if sandbox.ID == id {
			return sandbox.State
		}
	}
	return ""
}

func (m Model) vmSSHState(id string) state.SSHState {
	for _, vm := range m.snap.BYOVMs {
		if vm.ID == id {
			return vm.SSH
		}
	}
	return ""
}

func (m Model) vmAgentState(id string) state.AgentState {
	for _, vm := range m.snap.BYOVMs {
		if vm.ID == id {
			return vm.Agent
		}
	}
	return ""
}

func (m Model) bindingStatusDisplay(sandboxID, vmID string) string {
	_, statuses := m.bindingRolesAndStatuses(sandboxID, vmID)
	if len(statuses) == 0 {
		return "linked"
	}
	return strings.Join(statuses, ",")
}

func (m Model) bindingRolesAndStatuses(sandboxID, vmID string) ([]string, []string) {
	roleOrder := []state.BindingRole{state.RoleTerminal, state.RoleBrowser, state.RoleCUA}
	roles := make([]string, 0, len(roleOrder))
	statuses := []string{}
	seenRoles := map[state.BindingRole]bool{}
	seenStatuses := map[state.BindingStatus]bool{}
	for _, role := range roleOrder {
		for _, binding := range m.snap.Bindings {
			if binding.SandboxID != sandboxID || binding.VMID != vmID || binding.Role != role {
				continue
			}
			if !seenRoles[role] {
				roles = append(roles, shortRole(role))
				seenRoles[role] = true
			}
			if binding.Status != "" && !seenStatuses[binding.Status] {
				statuses = append(statuses, string(binding.Status))
				seenStatuses[binding.Status] = true
			}
		}
	}
	return roles, statuses
}

func splitBYOVMTarget(target string) (string, string, string) {
	target = strings.TrimSpace(target)
	user := "ubuntu"
	host := target
	if at := strings.LastIndex(target, "@"); at >= 0 && at < len(target)-1 {
		if rawUser := strings.TrimSpace(target[:at]); rawUser != "" {
			user = rawUser
		}
		host = target[at+1:]
	}
	name := strings.NewReplacer(".", "-", ":", "-", "_", "-").Replace(host)
	if name == "" {
		name = "byovm"
	}
	return name, user, host
}
