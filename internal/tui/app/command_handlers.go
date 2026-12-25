// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

func (m Model) dispatchNavigationHandler(spec commandSpec) (tea.Model, tea.Cmd, bool) {
	switch spec.Handler {
	case handlerGotoTasks:
		return m.openAdvancedTab(0, nil)
	case handlerGotoSandboxes:
		return m.openAdvancedTab(1, nil)
	case handlerGotoVMs:
		return m.openAdvancedTab(2, nil)
	case handlerGotoInference:
		return m.openAdvancedTab(3, nil)
	case handlerGotoLogs:
		return m.openAdvancedTab(4, nil)
	case handlerGotoSettings:
		return m.openAdvancedTab(5, nil)
	case handlerNewSandbox:
		return m.openAdvancedTab(1, keyMsg("n"))
	case handlerNewVM:
		return m.openAdvancedTab(2, keyMsg("a"))
	case handlerDownVMShortcut:
		return m.openAdvancedTab(2, keyMsg("d"))
	case handlerNewRouteShortcut:
		return m.openAdvancedTab(3, keyMsg("n"))
	case handlerToggleFollow:
		return m.openAdvancedTab(4, keyMsg("f"))
	case handlerHelpOpen:
		m.help.Open()
		return m, nil, true
	case handlerQuit:
		return m, tea.Quit, true
	case handlerTUIAlreadyRunning:
		return m.toastOnly("already running noca tui"), nil, true
	default:
		return m, nil, false
	}
}

func (m Model) openAdvancedTab(tab int, msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	m.simpleMode = false
	m.active = tab
	if msg == nil {
		return m, nil, true
	}
	model, cmd := m.routeToTab(msg)
	return model, cmd, true
}

func (m Model) dispatchRouterHandler(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd, bool) {
	switch spec.Handler {
	case handlerRouterRouteAdd:
		model, cmd := m.handleRouterRouteAdd(vals)
		return model, cmd, true
	case handlerRouterRouteUpdate:
		model, cmd := m.handleRouterRouteUpdate(vals)
		return model, cmd, true
	case handlerRouterRouteRemove:
		model, cmd := m.handleRouterRouteRemove(vals)
		return model, cmd, true
	default:
		return m, nil, false
	}
}

func (m Model) handleRouterRouteAdd(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openInferenceRouteAction(keyMsg("n"))
	}
	timeout, err := parseTimeout(vals["timeout"])
	if err != nil {
		return m.toastOnly(err.Error()), nil
	}
	provider := strings.TrimSpace(vals["provider"])
	if provider == "" {
		return m.toastOnly("provider is required"), nil
	}
	capability := defaultRouteCapability(vals["capability"])
	m.runtime.AddRoute(strings.TrimSpace(vals["alias"]), state.ProviderKind(provider), strings.TrimSpace(vals["model"]), capability, timeout)
	return m.toastOnly("route add requested"), nil
}

func (m Model) handleRouterRouteUpdate(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openInferenceRouteAction(keyMsg("e"))
	}
	timeout, err := parseTimeout(vals["timeout"])
	if err != nil {
		return m.toastOnly(err.Error()), nil
	}
	m.runtime.UpdateRoute(
		strings.TrimSpace(vals["old_alias"]),
		strings.TrimSpace(vals["alias"]),
		state.ProviderKind(strings.TrimSpace(vals["provider"])),
		strings.TrimSpace(vals["model"]),
		defaultRouteCapability(vals["capability"]),
		timeout,
	)
	return m.toastOnly("route update requested"), nil
}

func defaultRouteCapability(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "chat"
	}
	return value
}

func (m Model) handleRouterRouteRemove(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openInferenceRouteAction(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m.runtime.RemoveRoute(strings.TrimSpace(vals["alias"]))
	return m.toastOnly("route remove requested"), nil
}

func (m Model) openInferenceRouteAction(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.simpleMode = false
	m.active = 3
	m.inference.FocusRoutes()
	return m.routeToTab(msg)
}

func (m Model) dispatchProviderHandler(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd, bool) {
	switch spec.Handler {
	case handlerProviderCreate:
		model, cmd := m.handleProviderCreate(vals)
		return model, cmd, true
	case handlerProviderUpdate:
		model, cmd := m.handleProviderUpdate(vals)
		return model, cmd, true
	case handlerProviderDelete:
		model, cmd := m.handleProviderDelete(vals)
		return model, cmd, true
	default:
		return m, nil, false
	}
}

func (m Model) handleProviderCreate(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openInferenceProviderAction(keyMsg("a"))
	}
	m.runtime.AddProvider(strings.TrimSpace(vals["name"]), strings.TrimSpace(vals["type"]), strings.TrimSpace(vals["base_url"]), strings.TrimSpace(vals["key"]))
	return m.toastOnly("provider add requested"), nil
}

func (m Model) handleProviderUpdate(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openInferenceProviderAction(keyMsg("e"))
	}
	m.runtime.UpdateProvider(strings.TrimSpace(vals["name"]), strings.TrimSpace(vals["type"]), strings.TrimSpace(vals["base_url"]), strings.TrimSpace(vals["key"]))
	return m.toastOnly("provider update requested"), nil
}

func (m Model) handleProviderDelete(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openInferenceProviderAction(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m.runtime.RemoveProvider(strings.TrimSpace(vals["name"]))
	return m.toastOnly("provider remove requested"), nil
}

func (m Model) openInferenceProviderAction(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.simpleMode = false
	m.active = 3
	m.inference.FocusProviders()
	return m.routeToTab(msg)
}

func (m Model) dispatchTargetHandler(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd, bool) {
	switch spec.Handler {
	case handlerSandboxCreate:
		model, cmd := m.handleSandboxCreate(vals)
		return model, cmd, true
	case handlerSandboxDestroy:
		model, cmd := m.handleSandboxDestroy()
		return model, cmd, true
	case handlerSandboxLog:
		model, cmd := m.handleSandboxLog()
		return model, cmd, true
	case handlerTargetSelect:
		return m.openTargetSelect(), nil, true
	case handlerTargetCreate:
		model, cmd := m.handleTargetFormCommand(spec, vals, m.handleTargetCreate)
		return model, cmd, true
	case handlerTargetDestroy:
		model, cmd := m.handleTargetFormCommand(spec, vals, m.handleTargetDestroy)
		return model, cmd, true
	case handlerGatewayDestroy:
		model, cmd := m.handleGatewayDestroy(spec, vals)
		return model, cmd, true
	case handlerTargetEdit:
		model, cmd := m.handleTargetFormCommand(spec, vals, m.handleTargetEdit)
		return model, cmd, true
	default:
		return m, nil, false
	}
}

func (m Model) handleSandboxCreate(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals != nil {
		m.runtime.ProvisionSandboxWithOptions(provisionRequestFromValues(vals))
		return m.toastOnly("provisioning requested"), nil
	}
	m.simpleMode = false
	m.active = 1
	return m.routeToTab(keyMsg("n"))
}

func (m Model) handleSandboxDestroy() (tea.Model, tea.Cmd) {
	if id := m.selectedSandboxID(); id != "" {
		m.runtime.DestroySandbox(id)
		return m.toastOnly("sandbox destroy requested"), nil
	}
	return m.toastOnly("select a sandbox first"), nil
}

func (m Model) handleSandboxLog() (tea.Model, tea.Cmd) {
	id := m.selectedSandboxID()
	if id == "" {
		return m.toastOnly("select a sandbox first"), nil
	}
	m.runtime.FetchSandboxLog(id)
	return m.toastOnly("sandbox log requested"), nil
}

func (m Model) handleTargetFormCommand(spec commandSpec, vals map[string]string, action func(map[string]string) Model) (tea.Model, tea.Cmd) {
	if vals != nil {
		return action(vals), nil
	}
	return m.openCommandForm(spec.ID, spec.formTitle(), m.fieldsForCommand(spec, m.commandInitialValues(spec)))
}

func (m Model) handleGatewayDestroy(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd) {
	if vals == nil {
		return m.openCommandForm(spec.ID, spec.formTitle(), m.fieldsForCommand(spec, m.commandInitialValues(spec)))
	}
	if strings.TrimSpace(vals["confirm"]) != "yes" {
		return m.toastOnly("gateway destroy canceled"), nil
	}
	return m.runCommandSpec(spec, vals)
}

func (m Model) dispatchTaskHandler(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd, bool) {
	if spec.Handler != handlerTaskStart {
		return m, nil, false
	}
	if m.runtime == nil {
		return m.toastOnly("task runtime unavailable"), nil, true
	}
	runID := m.runtime.StartTask(state.TaskRunRequest{
		RunID:     strings.TrimSpace(vals["run_id"]),
		SandboxID: strings.TrimSpace(vals["target"]),
		Prompt:    strings.TrimSpace(vals["query"]),
	})
	if runID == "" {
		return m.toastOnly("task start unavailable"), nil, true
	}
	m.tasks.subscribed[runID] = true
	cmd := func() tea.Msg { return RequestBridgeStreamMsg{RunID: runID} }
	return m.toastOnly("task start requested"), cmd, true
}

func (m Model) dispatchVMHandler(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd, bool) {
	switch spec.Handler {
	case handlerVMCreate, handlerVMAdd:
		model, cmd := m.handleVMCreateOrAdd(spec.Handler, vals)
		return model, cmd, true
	case handlerVMTest:
		model, cmd := m.handleVMTest(vals)
		return model, cmd, true
	case handlerVMDown:
		model, cmd := m.handleVMDown(vals)
		return model, cmd, true
	case handlerVMDashboard:
		m.runtime.OpenVMDashboard()
		return m.toastOnly("vm dashboard requested"), nil, true
	default:
		return m, nil, false
	}
}

func (m Model) handleVMCreateOrAdd(handler commandHandler, vals map[string]string) (tea.Model, tea.Cmd) {
	if handler == handlerVMCreate && vals != nil {
		m.runtime.CreateVM(state.VMCreateRequest{Name: strings.TrimSpace(vals["name"])})
		return m.toastOnly("creating VM"), nil
	}
	if handler == handlerVMAdd && vals != nil {
		req := addRemoteRequestFromValues(vals)
		m.byovm.pendingSelectVMID = m.runtime.AddBYOVM(req)
		return m.toastOnly("registering remote VM " + req.Name), nil
	}
	m.simpleMode = false
	m.active = 2
	return m.routeToTab(keyMsg("a"))
}

func (m Model) handleVMTest(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals != nil {
		m.runtime.TestBYOVM(strings.TrimSpace(vals["name"]))
		return m.toastOnly("vm test requested"), nil
	}
	m.simpleMode = false
	m.active = 2
	return m.routeToTab(keyMsg("t"))
}

func (m Model) handleVMDown(vals map[string]string) (tea.Model, tea.Cmd) {
	if vals != nil {
		name := strings.TrimSpace(vals["name"])
		m.runtime.DownVM(name)
		return m.toastOnly("destroying " + name), nil
	}
	m.simpleMode = false
	m.active = 2
	return m.routeToTab(keyMsg("d"))
}
