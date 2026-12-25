// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

func TestTargetCreateDefaultsUseUnlinkedResources(t *testing.T) {
	m := targetFixtureModel()
	spec, ok := commandByID("target.create")
	if !ok {
		t.Fatal("target.create missing from command catalog")
	}

	values := m.commandInitialValues(spec)

	for key, want := range map[string]string{
		"sandbox_source": targetSourceExisting,
		"sandbox":        "free-box",
		"compute_source": targetSourceExisting,
		"vm":             "free-vm",
	} {
		if got := values[key]; got != want {
			t.Fatalf("target.create initial %s = %q, want %q; all values: %#v", key, got, want, values)
		}
	}
}

func TestTargetCreateDefaultsToNewWhenNoUnlinkedResourcesExist(t *testing.T) {
	m := targetFixtureModel()
	m.snap.Sandboxes = m.snap.Sandboxes[1:]
	m.snap.BYOVMs = m.snap.BYOVMs[1:]
	m.sandboxes.SetSnapshot(m.snap)
	m.byovm.SetSnapshot(m.snap)
	spec, ok := commandByID("target.create")
	if !ok {
		t.Fatal("target.create missing from command catalog")
	}

	values := m.commandInitialValues(spec)

	if got := values["sandbox_source"]; got != targetSourceNew {
		t.Fatalf("sandbox_source = %q, want %q; all values: %#v", got, targetSourceNew, values)
	}
	if got := values["compute_source"]; got != targetComputeMultipass {
		t.Fatalf("compute_source = %q, want %q; all values: %#v", got, targetComputeMultipass, values)
	}

	fields := m.fieldsForCommand(spec, values)
	if got := strings.Join(fieldByKey(t, fields, "sandbox_source").Options, ","); got != targetSourceNew {
		t.Fatalf("sandbox_source options = %q, want %q", got, targetSourceNew)
	}
	if got := strings.Join(fieldByKey(t, fields, "compute_source").Options, ","); got != strings.Join([]string{targetComputeMultipass, targetComputeBYOVM}, ",") {
		t.Fatalf("compute_source options = %q, want multipass,byovm", got)
	}
	form := ui.NewForm("Target Create", fields)
	formValues := form.Values()
	if got := formValues["sandbox_source"]; got != targetSourceNew {
		t.Fatalf("form sandbox_source = %q, want %q", got, targetSourceNew)
	}
	if got := formValues["compute_source"]; got != targetComputeMultipass {
		t.Fatalf("form compute_source = %q, want %q", got, targetComputeMultipass)
	}
}

func TestTargetDestroyAndEditDefaultToLinkedPair(t *testing.T) {
	m := targetFixtureModel()
	for _, id := range []string{"target.destroy", "target.edit"} {
		spec, ok := commandByID(id)
		if !ok {
			t.Fatalf("%s missing from command catalog", id)
		}
		values := m.commandInitialValues(spec)
		if got := values["sandbox"]; got != "sbx-linked" {
			t.Fatalf("%s sandbox = %q, want sbx-linked; all values: %#v", id, got, values)
		}
		if got := values["vm"]; got != "vm-linked" {
			t.Fatalf("%s vm = %q, want vm-linked; all values: %#v", id, got, values)
		}
	}
}

func TestTargetCreateFormSectionsUseUnlinkedOptions(t *testing.T) {
	m := targetFixtureModel()
	spec, ok := commandByID("target.create")
	if !ok {
		t.Fatal("target.create missing from command catalog")
	}
	values := m.commandInitialValues(spec)
	fields := m.fieldsForCommand(spec, values)

	if got := fieldByKey(t, fields, "sandbox").Options; strings.Join(got, ",") != "free-box" {
		t.Fatalf("sandbox options = %#v, want only free-box", got)
	}
	if got := fieldByKey(t, fields, "vm").Options; strings.Join(got, ",") != "free-vm" {
		t.Fatalf("vm options = %#v, want only free-vm", got)
	}
	for _, unsupported := range []string{"lite", "segment"} {
		if hasField(fields, unsupported) {
			t.Fatalf("target.create should not expose unsupported sandbox create field %q", unsupported)
		}
	}

	m.commandID = "target.create"
	m.commandForm = ui.NewForm("Target Create", fields)
	view := stripANSI(m.targetCreateFormCard())
	for _, want := range []string{"Target Create", "Sandbox", "VM / BYOVM", "free-box", "free-vm", "←/→ choose"} {
		if !strings.Contains(view, want) {
			t.Fatalf("target create card missing %q:\n%s", want, view)
		}
	}
	for _, unsupported := range []string{"Lite", "Segment"} {
		if strings.Contains(view, unsupported) {
			t.Fatalf("target create card should not expose unsupported sandbox option %q:\n%s", unsupported, view)
		}
	}
}

func TestTargetEditFormUsesTwoColumnSections(t *testing.T) {
	m := targetFixtureModel()
	spec, ok := commandByID("target.edit")
	if !ok {
		t.Fatal("target.edit missing from command catalog")
	}
	values := m.commandInitialValues(spec)
	fields := m.fieldsForCommand(spec, values)
	for _, unsupported := range []string{"lite", "segment"} {
		if hasField(fields, unsupported) {
			t.Fatalf("target.edit should not expose unsupported sandbox create field %q", unsupported)
		}
	}

	m.commandID = "target.edit"
	m.commandForm = ui.NewForm("Target Edit", fields)
	view := stripANSI(m.targetEditFormCard())
	for _, want := range []string{
		"Target Edit",
		"Sandbox",
		"VM / BYOVM",
		"Current sandbox",
		"Current VM",
		"New sandbox source",
		"New compute source",
		"BYOVM password",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("target edit card missing %q:\n%s", want, view)
		}
	}
	for _, unsupported := range []string{"Lite", "Segment"} {
		if strings.Contains(view, unsupported) {
			t.Fatalf("target edit card should not expose unsupported sandbox option %q:\n%s", unsupported, view)
		}
	}
}

func TestTargetSelectSwitchesActivePair(t *testing.T) {
	m := targetFixtureModel()
	m.snap.Sandboxes = append(m.snap.Sandboxes, state.Sandbox{ID: "sbx-alt", Name: "alt-box", State: state.SandboxReady})
	m.snap.BYOVMs = append(m.snap.BYOVMs, state.BYOVM{ID: "vm-alt", Name: "alt-vm", SSH: state.SSHUp})
	m.snap.Bindings = append(m.snap.Bindings, state.Binding{
		SandboxID: "sbx-alt",
		VMID:      "vm-alt",
		Role:      state.RoleTerminal,
		Status:    state.BindingActive,
	})
	m.sandboxes.SetSnapshot(m.snap)
	m.byovm.SetSnapshot(m.snap)

	m = m.openTargetSelect()
	entries := m.simpleVisibleEntries()
	m.simpleRow = simpleEntryIndex(t, entries, "alt-box -> alt-vm")
	m = m.selectTarget("sbx-alt", "vm-alt")

	if got, want := m.headerTargetLabel(), "alt-box -> alt-vm"; got != want {
		t.Fatalf("header target = %q, want %q", got, want)
	}
	spec, ok := commandByID("cli.task.start")
	if !ok {
		t.Fatal("cli.task.start missing from command catalog")
	}
	if got := m.commandInitialValues(spec)["target"]; got != "sbx-alt" {
		t.Fatalf("task target initial = %q, want sbx-alt", got)
	}
	for _, entry := range m.simpleVisibleEntries() {
		if entry.SandboxID == "sbx-alt" && entry.VMID == "vm-alt" {
			if entry.Detail != "active" {
				t.Fatalf("selected target detail = %q, want active", entry.Detail)
			}
			return
		}
	}
	t.Fatalf("selected target row not found: %s", formatEntries(m.simpleVisibleEntries()))
}

func TestTaskTargetFallsBackToSelectedSandboxWhenUnlinked(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		DefaultSbx: "sbx-foo",
		Sandboxes:  []state.Sandbox{{ID: "sbx-foo", Name: "foo-box", State: state.SandboxReady}},
	}
	m.sandboxes.SetSnapshot(m.snap)
	m.byovm.SetSnapshot(m.snap)

	spec, ok := commandByID("cli.task.start")
	if !ok {
		t.Fatal("cli.task.start missing from command catalog")
	}
	if got := m.commandInitialValues(spec)["target"]; got != "sbx-foo" {
		t.Fatalf("task target initial = %q, want sbx-foo (fallback to selected sandbox when no binding exists)", got)
	}
}

func targetFixtureModel() Model {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		DefaultSbx: "sbx-linked",
		Sandboxes: []state.Sandbox{
			{ID: "sbx-free", Name: "free-box", State: state.SandboxReady},
			{ID: "sbx-linked", Name: "linked-box", State: state.SandboxReady},
		},
		BYOVMs: []state.BYOVM{
			{ID: "vm-free", Name: "free-vm", SSH: state.SSHUp},
			{ID: "vm-linked", Name: "linked-vm", SSH: state.SSHUp},
		},
		Bindings: []state.Binding{{
			SandboxID: "sbx-linked",
			VMID:      "vm-linked",
			Role:      state.RoleTerminal,
			Status:    state.BindingActive,
		}},
	}
	m.sandboxes.SetSnapshot(m.snap)
	m.byovm.SetSnapshot(m.snap)
	m.simplePath = []string{"manage"}
	for i, entry := range m.simpleVisibleEntries() {
		if entry.Label == "target" {
			m.simpleRow = i
			break
		}
	}
	return m
}

func fieldByKey(t *testing.T, fields []ui.Field, key string) ui.Field {
	t.Helper()
	for _, field := range fields {
		if field.Key == key {
			return field
		}
	}
	t.Fatalf("field %q not found", key)
	return ui.Field{}
}

func hasField(fields []ui.Field, key string) bool {
	for _, field := range fields {
		if field.Key == key {
			return true
		}
	}
	return false
}
