// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"reflect"
	"strings"
	"testing"

	"ansy/oca/internal/tui/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestCommandCatalogFeedsPalette(t *testing.T) {
	paletteIDs := uniquePaletteCommandIDs(t)
	assertCatalogCommandsInPalette(t, paletteIDs)
}

func uniquePaletteCommandIDs(t *testing.T) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	for _, entry := range commandPaletteEntries() {
		if ids[entry.ID] {
			t.Fatalf("duplicate palette command id %q", entry.ID)
		}
		ids[entry.ID] = true
	}
	return ids
}

func assertCatalogCommandsInPalette(t *testing.T, paletteIDs map[string]bool) {
	t.Helper()
	catalogIDs := map[string]bool{}
	for _, spec := range commandCatalog {
		if catalogIDs[spec.ID] {
			t.Fatalf("duplicate catalog command id %q", spec.ID)
		}
		catalogIDs[spec.ID] = true
		if spec.ID == runTaskCmdID {
			if paletteIDs[spec.ID] {
				t.Fatalf("%q is a simple-mode launcher and must not appear in the advanced palette", spec.ID)
			}
			continue
		}
		if !paletteIDs[spec.ID] {
			t.Fatalf("catalog command %q is not present in palette entries", spec.ID)
		}
		if got, ok := commandByID(spec.ID); !ok || got.ID != spec.ID {
			t.Fatalf("commandByID(%q) = %#v, %v", spec.ID, got, ok)
		}
	}
}

func TestCommandCatalogBuildsCLIArgs(t *testing.T) {
	spec, ok := commandByID("cli.sandbox.edit")
	if !ok {
		t.Fatal("cli.sandbox.edit missing from command catalog")
	}
	got := commandArgs(spec, map[string]string{
		"target": "sbx-live",
		"parser": "on",
	})
	want := []string{"sandbox", "edit", "sbx-live", "--parser"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandArgs() = %#v, want %#v", got, want)
	}
	for _, field := range spec.Fields {
		if field.Key == "lite" || field.Key == "segment" {
			t.Fatalf("cli.sandbox.edit exposes unsupported field %q", field.Key)
		}
	}
	got = commandArgs(spec, map[string]string{"target": "sbx-live", "parser": "off"})
	want = []string{"sandbox", "edit", "sbx-live", "--no-parser"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandArgs(parser=off) = %#v, want %#v", got, want)
	}
	got = commandArgs(spec, map[string]string{"target": "sbx-live", "parser": ""})
	want = []string{"sandbox", "edit", "sbx-live"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandArgs(parser blank) = %#v, want %#v", got, want)
	}

	spec, ok = commandByID("cli.sandbox.link")
	if !ok {
		t.Fatal("cli.sandbox.link missing from command catalog")
	}
	got = commandArgs(spec, map[string]string{
		"sandbox": "sbx-live",
		"vm":      "vm-live",
		"role":    "terminal",
	})
	want = []string{"sandbox", "link", "sbx-live", "vm-live"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandArgs() = %#v, want %#v", got, want)
	}

	spec, ok = commandByID("cli.sandbox.unlink")
	if !ok {
		t.Fatal("cli.sandbox.unlink missing from command catalog")
	}
	got = commandArgs(spec, map[string]string{
		"sandbox": "sbx-live",
		"vm":      "vm-live",
		"role":    "terminal",
	})
	want = []string{"sandbox", "unlink", "sbx-live"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandArgs() = %#v, want %#v", got, want)
	}

	spec, ok = commandByID("cli.vm.credentials")
	if !ok {
		t.Fatal("cli.vm.credentials missing from command catalog")
	}
	got = commandArgs(spec, map[string]string{"name": "vm-live"})
	want = []string{"vm", "credentials", "vm-live"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandArgs() = %#v, want %#v", got, want)
	}
}

func TestSandboxSelectionDoesNotFallbackForCatalogCommands(t *testing.T) {
	m := New(state.NewRuntime())
	m.snap = state.Snapshot{
		DefaultSbx: "sbx-default",
		Sandboxes:  []state.Sandbox{{ID: "sbx-first"}},
	}

	if got := m.selectedSandboxID(); got != "" {
		t.Fatalf("selectedSandboxID() = %q, want no implicit fallback", got)
	}
}

func TestSandboxKillCommandRequiresExplicitSubmit(t *testing.T) {
	spec, ok := commandByID("cli.sandbox.kill")
	if !ok {
		t.Fatal("cli.sandbox.kill missing from command catalog")
	}
	if spec.RunWithInitial {
		t.Fatal("cli.sandbox.kill must not auto-run from dynamic initial values")
	}
}

func TestVMAddCommandTracksPendingVMSelection(t *testing.T) {
	runtime := state.NewRuntime(state.RuntimeOptions{Binary: "/bin/true"})
	m := New(runtime)
	spec, ok := commandByID("cli.vm.add")
	if !ok {
		t.Fatal("cli.vm.add missing from command catalog")
	}

	model, _ := m.dispatchCommandSpec(spec, map[string]string{
		"name":     "zaphod-dev",
		"host":     "10.477.225.248",
		"port":     "22",
		"user":     "ubuntu",
		"password": "secret",
		"os":       "ubuntu-24.04",
	})
	got := model.(Model)

	if got.byovm.pendingSelectVMID == "" {
		t.Fatal("VM add command should track the pending VM returned by the runtime")
	}
}

func TestTaskStartCommandUsesCurrentTaskContract(t *testing.T) {
	spec, ok := commandByID("cli.task.start")
	if !ok {
		t.Fatal("cli.task.start missing from command catalog")
	}
	if spec.Handler == handlerNone {
		t.Fatal("cli.task.start should use the runtime task launcher")
	}

	gotFields := make([]string, 0, len(spec.Fields))
	for _, field := range spec.Fields {
		gotFields = append(gotFields, field.Key)
	}
	wantFields := []string{"target", "query", "run_id"}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Fatalf("task start fields = %#v, want %#v", gotFields, wantFields)
	}
}

func TestTaskCommandsExposeCurrentTaskIDContract(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want []string
	}{
		{
			id:   "cli.task.stop",
			want: []string{"task", "stop", "sbx-live", "--task-id", "run_2000"},
		},
		{
			id:   "cli.task.status",
			want: []string{"task", "status", "sbx-live", "--task-id", "run_2000"},
		},
		{
			id:   "cli.task.logs",
			want: []string{"task", "logs", "sbx-live", "--task-id", "run_2000"},
		},
		{
			id:   "cli.task.destroy",
			want: []string{"task", "destroy", "sbx-live", "--task-id", "run_2000"},
		},
	} {
		spec, ok := commandByID(tc.id)
		if !ok {
			t.Fatalf("%s missing from command catalog", tc.id)
		}
		got := commandArgs(spec, map[string]string{"target": "sbx-live", "task_id": "run_2000"})
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s commandArgs() = %#v, want %#v", tc.id, got, tc.want)
		}
	}
}

func TestComplexCommandsUseHandlers(t *testing.T) {
	for _, id := range []string{"cli.vm.create", "cli.vm.dashboard", "cli.sandbox.create", "cli.router.route.add"} {
		spec, ok := commandByID(id)
		if !ok {
			t.Fatalf("%s missing from command catalog", id)
		}
		if spec.Handler == handlerNone {
			t.Fatalf("%s should use a complex handler", id)
		}
	}
}

func TestGatewayCommandsRefreshSnapshot(t *testing.T) {
	for _, id := range []string{
		"cli.gateway.start",
		"cli.gateway.status",
		"cli.gateway.stop",
		"cli.gateway.destroy",
		"cli.gateway.info",
		"cli.gateway.select",
	} {
		spec, ok := commandByID(id)
		if !ok {
			t.Fatalf("%s missing from command catalog", id)
		}
		if !spec.RefreshAfter {
			t.Fatalf("%s RefreshAfter = false, want true so header state follows gateway output", id)
		}
	}
}

func TestGatewayDestroyHandlerConfirmsBeforeRunning(t *testing.T) {
	runtime := state.NewRuntime(state.RuntimeOptions{Binary: "/bin/true"})
	m := New(runtime)
	spec, ok := commandByID("cli.gateway.destroy")
	if !ok {
		t.Fatal("cli.gateway.destroy missing from command catalog")
	}

	model, _ := m.dispatchCommandHandler(spec, nil)
	got := model.(Model)
	if got.commandID != spec.ID {
		t.Fatalf("initial invocation commandID = %q, want confirmation form for %q", got.commandID, spec.ID)
	}

	model, _ = got.dispatchCommandHandler(spec, map[string]string{"confirm": "no"})
	got = model.(Model)
	if got.toast != "gateway destroy canceled" {
		t.Fatalf("non-yes confirmation toast = %q, want cancellation", got.toast)
	}

	model, _ = got.dispatchCommandHandler(spec, map[string]string{"confirm": "yes"})
	got = model.(Model)
	if got.toast != "gateway destroy requested" {
		t.Fatalf("yes confirmation toast = %q, want command request", got.toast)
	}
}

func TestCLISurfaceHasCatalogEntries(t *testing.T) {
	expected := []string{
		"cli.help",
		"cli.actions",
		"cli.status",
		"cli.version",
		"cli.login",
		"cli.logout",
		"cli.upgrade",
		"cli.tui",
		"cli.completion.bash",
		"cli.completion.fish",
		"cli.completion.powershell",
		"cli.completion.zsh",
		"cli.gateway.start",
		"cli.gateway.status",
		"cli.gateway.stop",
		"cli.gateway.destroy",
		"cli.gateway.info",
		"cli.gateway.select",
		"cli.router.start",
		"cli.router.stop",
		"cli.router.restart",
		"cli.router.status",
		"cli.router.probe",
		"cli.router.route.add",
		"cli.router.route.list",
		"cli.router.route.update",
		"cli.router.route.remove",
		"cli.router.route.test",
		"cli.router.provider.create",
		"cli.router.provider.list",
		"cli.router.provider.update",
		"cli.router.provider.delete",
		"cli.router.provider.test",
		"cli.sandbox.create",
		"cli.sandbox.destroy",
		"cli.sandbox.edit",
		"cli.sandbox.list",
		"cli.sandbox.status",
		"cli.sandbox.info",
		"cli.sandbox.model.list",
		"cli.sandbox.model.set",
		"cli.sandbox.link",
		"cli.sandbox.unlink",
		"cli.sandbox.kill",
		"cli.sandbox.log",
		"target.select",
		"target.create",
		"target.destroy",
		"target.edit",
		"cli.task.list",
		"cli.task.start",
		"cli.task.stop",
		"cli.task.status",
		"cli.task.logs",
		"cli.task.destroy",
		"cli.vm.create",
		"cli.vm.add",
		"cli.vm.list",
		"cli.vm.remove",
		"cli.vm.destroy",
		"cli.vm.test",
		"cli.vm.dashboard",
		"cli.vm.credentials",
	}
	for _, id := range expected {
		if _, ok := commandByID(id); !ok {
			t.Fatalf("%s missing from command catalog", id)
		}
	}
}

func TestRunTaskCommandIsSingleFieldLauncher(t *testing.T) {
	spec, ok := commandByID("ui.task.run")
	if !ok {
		t.Fatal("ui.task.run missing from command catalog")
	}
	if spec.Handler != handlerTaskStart {
		t.Fatalf("ui.task.run handler = %q, want handlerTaskStart", spec.Handler)
	}
	gotFields := make([]string, 0, len(spec.Fields))
	for _, field := range spec.Fields {
		gotFields = append(gotFields, field.Key)
	}
	if !reflect.DeepEqual(gotFields, []string{"query"}) {
		t.Fatalf("ui.task.run fields = %#v, want [query]", gotFields)
	}
	if spec.DynamicInitial["target"] != selectorTaskTarget {
		t.Fatalf("ui.task.run should inject the active target via DynamicInitial")
	}
}

func TestRunTaskCommandOpensSingleFieldModal(t *testing.T) {
	var model tea.Model = New(state.NewRuntime())
	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 48})
	model, _ = model.Update(SnapshotMsg(readyTargetSnapshot()))
	m := model.(Model)
	m = m.selectTarget("sbx1", "vm1")

	out, _ := m.dispatchCatalogCommand("ui.task.run")
	got := out.(Model)
	if got.commandID != "ui.task.run" {
		t.Fatalf("commandID = %q, want ui.task.run", got.commandID)
	}
	view := stripANSI(got.commandFormCard())
	if !strings.Contains(view, "Run Task") || !strings.Contains(view, "Query") {
		t.Fatalf("run task modal should show title + Query field:\n%s", limitLines(view, 40))
	}
	for _, banned := range []string{"Run ID", "Target"} {
		if strings.Contains(view, banned) {
			t.Fatalf("run task modal should be single-field, found %q:\n%s", banned, limitLines(view, 40))
		}
	}
}
