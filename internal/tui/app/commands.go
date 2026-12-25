// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

type commandHandler string

const (
	helpOpenCommandID     = "help.open"
	requestedSuffix       = " requested"
	sandboxIDPlaceholder  = "sandbox id"
	targetCreateCommandID = "target.create"
	taskIDCLIFlag         = "--task-id"
	taskIDFieldLabel      = "Task ID"
	taskIDPlaceholder     = "run_..."
	vmNamePlaceholder     = "vm name"

	handlerNone commandHandler = ""

	handlerGotoTasks         commandHandler = "goto.tasks"
	handlerGotoSandboxes     commandHandler = "goto.sandboxes"
	handlerGotoVMs           commandHandler = "goto.vms"
	handlerGotoInference     commandHandler = "goto.inference"
	handlerGotoLogs          commandHandler = "goto.logs"
	handlerGotoSettings      commandHandler = "goto.settings"
	handlerNewSandbox        commandHandler = "new.sandbox"
	handlerNewVM             commandHandler = "new.vm"
	handlerDownVMShortcut    commandHandler = "down.vm"
	handlerNewRouteShortcut  commandHandler = "new.route"
	handlerToggleFollow      commandHandler = "logs.toggle-follow"
	handlerHelpOpen          commandHandler = helpOpenCommandID
	handlerQuit              commandHandler = "quit"
	handlerTUIAlreadyRunning commandHandler = "tui.already-running"
	handlerRouterRouteAdd    commandHandler = "router.route.add"
	handlerRouterRouteUpdate commandHandler = "router.route.update"
	handlerRouterRouteRemove commandHandler = "router.route.remove"
	handlerProviderCreate    commandHandler = "router.provider.create"
	handlerProviderUpdate    commandHandler = "router.provider.update"
	handlerProviderDelete    commandHandler = "router.provider.delete"
	handlerSandboxCreate     commandHandler = "sandbox.create"
	handlerSandboxDestroy    commandHandler = "sandbox.destroy"
	handlerSandboxLog        commandHandler = "sandbox.log"
	handlerTargetSelect      commandHandler = "target.select"
	handlerTargetCreate      commandHandler = targetCreateCommandID
	handlerTargetDestroy     commandHandler = "target.destroy"
	handlerGatewayDestroy    commandHandler = "gateway.destroy"
	handlerTargetEdit        commandHandler = "target.edit"
	handlerTaskStart         commandHandler = "task.start"
	handlerVMCreate          commandHandler = "vm.create"
	handlerVMAdd             commandHandler = "vm.add"
	handlerVMTest            commandHandler = "vm.test"
	handlerVMDown            commandHandler = "vm.down"
	handlerVMDashboard       commandHandler = "vm.dashboard"
)

type commandSelector string

const (
	selectorSandbox         commandSelector = "sandbox"
	selectorVM              commandSelector = "vm"
	selectorUnlinkedSandbox commandSelector = "unlinked_sandbox"
	selectorUnlinkedVM      commandSelector = "unlinked_vm"
	selectorTargetSandbox   commandSelector = "target_sandbox"
	selectorTargetVM        commandSelector = "target_vm"
	selectorTaskTarget      commandSelector = "task_target"
	selectorRoute           commandSelector = "route"
	selectorProvider        commandSelector = "provider"
)

type commandArg struct {
	value    string
	field    string
	flag     string
	optional bool
	// flagOnlyMatch, when non-empty, makes commandArgs emit flag (with no
	// trailing value) only if the field value equals this string. Used for
	// boolean CLI switches like --parser / --no-parser.
	flagOnlyMatch string
}

type commandSpec struct {
	ID           string
	Label        string
	Hint         string
	RunLabel     string
	Args         []commandArg
	Source       state.LogSource
	RefreshAfter bool
	OutputLimit  int

	FormTitle      string
	Fields         []ui.Field
	DynamicInitial map[string]commandSelector
	RunWithInitial bool

	Handler commandHandler
}

type commandOption func(*commandSpec)

func lit(value string) commandArg {
	return commandArg{value: value}
}

func field(key string) commandArg {
	return commandArg{field: key}
}

// optFlag emits flag alone (with no value) when the named field equals
// matchValue. Used for bool CLI flags such as --parser / --no-parser
// where the TUI surface uses a single "on"/"off" select but the CLI
// expects flag-only switches.
func optFlag(flag, key, matchValue string) commandArg {
	return commandArg{flag: flag, field: key, optional: true, flagOnlyMatch: matchValue}
}

func commandPaletteEntries() []ui.PaletteCmd {
	out := make([]ui.PaletteCmd, 0, len(commandCatalog))
	for _, spec := range commandCatalog {
		// runTaskCmdID is a simple-mode-only launcher aliasing cli.task.start;
		// surfacing it in the advanced palette duplicates "Task start".
		if spec.ID == runTaskCmdID {
			continue
		}
		out = append(out, ui.PaletteCmd{ID: spec.ID, Label: spec.Label, Hint: spec.Hint})
	}
	return out
}

func (m Model) commandPaletteEntriesForMode() []ui.PaletteCmd {
	if !m.simpleMode {
		return commandPaletteEntries()
	}
	ids := simpleAllLeafCommandIDs()
	out := make([]ui.PaletteCmd, 0, len(ids)+2)
	for _, id := range ids {
		if spec, ok := commandByID(id); ok {
			out = append(out, ui.PaletteCmd{ID: spec.ID, Label: spec.Label, Hint: spec.Hint})
		}
	}
	out = append(out,
		ui.PaletteCmd{ID: helpOpenCommandID, Label: "Open help overlay", Hint: "?"},
		ui.PaletteCmd{ID: "quit", Label: "Quit NOCA CLI", Hint: "q"},
	)
	return out
}

func commandByID(id string) (commandSpec, bool) {
	for _, spec := range commandCatalog {
		if spec.ID == id {
			return spec, true
		}
	}
	return commandSpec{}, false
}

func simpleCommand(id, label, hint string, source state.LogSource, refresh bool, outputLimit int, args ...string) commandSpec {
	return commandSpec{
		ID:           id,
		Label:        label,
		Hint:         hint,
		RunLabel:     strings.Join(args, " "),
		Args:         literalArgs(args...),
		Source:       source,
		RefreshAfter: refresh,
		OutputLimit:  outputLimit,
	}
}

func literalArgs(args ...string) []commandArg {
	out := make([]commandArg, 0, len(args))
	for _, arg := range args {
		out = append(out, lit(arg))
	}
	return out
}

func formCommand(id, label, hint string, source state.LogSource, args []commandArg, fields []ui.Field, opts ...commandOption) commandSpec {
	spec := commandSpec{
		ID:          id,
		Label:       label,
		Hint:        hint,
		RunLabel:    hint,
		Args:        args,
		Source:      source,
		OutputLimit: 24,
		FormTitle:   label,
		Fields:      fields,
	}
	for _, opt := range opts {
		opt(&spec)
	}
	return spec
}

func argv(args ...commandArg) []commandArg {
	return args
}

func formFields(fields ...ui.Field) []ui.Field {
	return fields
}

func req(label, key, placeholder string) ui.Field {
	return ui.Field{Label: label, Key: key, Placeholder: placeholder, Required: true}
}

func text(label, key, placeholder string) ui.Field {
	return ui.Field{Label: label, Key: key, Placeholder: placeholder}
}

func refresh() commandOption {
	return func(spec *commandSpec) {
		spec.RefreshAfter = true
	}
}

func limit(n int) commandOption {
	return func(spec *commandSpec) {
		spec.OutputLimit = n
	}
}

func runLabel(label string) commandOption {
	return func(spec *commandSpec) {
		spec.RunLabel = label
	}
}

func formTitle(title string) commandOption {
	return func(spec *commandSpec) {
		spec.FormTitle = title
	}
}

func selectedInitials(initials map[string]commandSelector) commandOption {
	return func(spec *commandSpec) {
		spec.DynamicInitial = initials
	}
}

func selectedSandboxTarget() commandOption {
	return selectedInitials(map[string]commandSelector{"target": selectorSandbox})
}

func selectedSandboxAndVM() commandOption {
	return selectedInitials(map[string]commandSelector{
		"sandbox": selectorSandbox,
		"vm":      selectorVM,
	})
}

func selectedTargetCreate() commandOption {
	return selectedInitials(map[string]commandSelector{
		"sandbox": selectorUnlinkedSandbox,
		"vm":      selectorUnlinkedVM,
	})
}

func selectedTargetDestroy() commandOption {
	return selectedInitials(map[string]commandSelector{
		"sandbox": selectorTargetSandbox,
		"vm":      selectorTargetVM,
	})
}

func selectedTargetEdit() commandOption {
	return selectedInitials(map[string]commandSelector{
		"sandbox":     selectorTargetSandbox,
		"vm":          selectorTargetVM,
		"new_sandbox": selectorTargetSandbox,
		"new_vm":      selectorTargetVM,
	})
}

func selectedTaskTarget() commandOption {
	return selectedInitials(map[string]commandSelector{"target": selectorTaskTarget})
}

func selectedVMName() commandOption {
	return selectedInitials(map[string]commandSelector{"name": selectorVM})
}

func selectedRouteAlias() commandOption {
	return selectedInitials(map[string]commandSelector{"alias": selectorRoute})
}

func selectedProviderName() commandOption {
	return selectedInitials(map[string]commandSelector{"name": selectorProvider})
}

func runWithInitial() commandOption {
	return func(spec *commandSpec) {
		spec.RunWithInitial = true
	}
}

func withHandler(handler commandHandler) commandOption {
	return func(spec *commandSpec) {
		spec.Handler = handler
	}
}

var commandCatalog = []commandSpec{
	{ID: "goto.tasks", Label: "Go to Tasks", Hint: "1", Handler: handlerGotoTasks},
	{ID: "goto.sandboxes", Label: "Go to Sandboxes", Hint: "2", Handler: handlerGotoSandboxes},
	{ID: "goto.byovm", Label: "Go to VMs", Hint: "3", Handler: handlerGotoVMs},
	{ID: "goto.inference", Label: "Go to Inference Router", Hint: "4", Handler: handlerGotoInference},
	{ID: "goto.logs", Label: "Go to Logs", Hint: "5", Handler: handlerGotoLogs},
	{ID: "goto.settings", Label: "Go to Settings", Hint: "6", Handler: handlerGotoSettings},
	{ID: "new.sandbox", Label: "New managed sandbox", Hint: "n (Sandboxes)", Handler: handlerNewSandbox},
	{ID: "new.byovm", Label: "Add VM target", Hint: "a (VMs)", Handler: handlerNewVM},
	{ID: "down.vm", Label: "Down selected VM", Hint: "d (VMs)", Handler: handlerDownVMShortcut},
	{ID: "new.route", Label: "Add inference route", Hint: "n (Inference)", Handler: handlerNewRouteShortcut},
	{ID: "toggle.follow", Label: "Toggle follow (Logs)", Hint: "f (Logs)", Handler: handlerToggleFollow},
	{ID: helpOpenCommandID, Label: "Open help overlay", Hint: "?", Handler: handlerHelpOpen},

	simpleCommand("cli.help", "CLI help", "noca help", state.SourceCLI, false, 16, "help"),
	simpleCommand("cli.actions", "CLI actions list", "noca actions", state.SourceCLI, false, 32, "actions"),
	simpleCommand("cli.status", "CLI status", "noca status", state.SourceCLI, false, 24, "status"),
	simpleCommand("cli.version", "CLI version", "noca version", state.SourceCLI, false, 8, "version"),
	simpleCommand("cli.login", "CLI login", "noca login", state.SourceCLI, true, 24, "login"),
	simpleCommand("cli.logout", "CLI logout", "noca logout", state.SourceCLI, true, 24, "logout"),
	simpleCommand("cli.upgrade", "CLI upgrade", "noca upgrade", state.SourceCLI, false, 24, "upgrade"),
	simpleCommand("cli.completion.bash", "Completion script: bash", "completion bash", state.SourceCLI, false, 32, "completion", "bash"),
	simpleCommand("cli.completion.fish", "Completion script: fish", "completion fish", state.SourceCLI, false, 32, "completion", "fish"),
	simpleCommand("cli.completion.powershell", "Completion script: powershell", "completion powershell", state.SourceCLI, false, 32, "completion", "powershell"),
	simpleCommand("cli.completion.zsh", "Completion script: zsh", "completion zsh", state.SourceCLI, false, 32, "completion", "zsh"),
	{ID: "cli.tui", Label: "TUI command", Hint: "noca tui", Handler: handlerTUIAlreadyRunning},

	simpleCommand("cli.gateway.start", "Gateway start", "gateway start", state.SourceCLI, true, 32, "gateway", "start"),
	simpleCommand("cli.gateway.status", "Gateway status", "gateway status", state.SourceCLI, true, 32, "gateway", "status"),
	simpleCommand("cli.gateway.stop", "Gateway stop", "gateway stop", state.SourceCLI, true, 32, "gateway", "stop"),
	formCommand("cli.gateway.destroy", "Gateway destroy", "gateway destroy", state.SourceCLI,
		argv(lit("gateway"), lit("destroy"), optFlag("--yes", "confirm", "yes")),
		formFields(ui.Field{Label: "Confirm destructive action", Key: "confirm", Required: true, Options: []string{"no", "yes"}}),
		formTitle("Confirm Gateway Destroy"), refresh(), withHandler(handlerGatewayDestroy)),
	simpleCommand("cli.gateway.info", "Gateway info", "gateway info", state.SourceCLI, true, 32, "gateway", "info"),
	formCommand("cli.gateway.select", "Gateway select", "gateway select", state.SourceCLI,
		argv(lit("gateway"), lit("select"), field("gateway")),
		formFields(req("Gateway", "gateway", "gateway name")),
		formTitle("Gateway Select"),
		refresh(),
	),

	simpleCommand("cli.router.start", "Router start", "router start", state.SourceInference, true, 24, "router", "start"),
	simpleCommand("cli.router.stop", "Router stop", "router stop", state.SourceInference, true, 24, "router", "stop"),
	simpleCommand("cli.router.restart", "Router restart", "router restart", state.SourceInference, true, 24, "router", "restart"),
	simpleCommand("cli.router.status", "Router status", "router status", state.SourceInference, true, 32, "router", "status"),
	formCommand("cli.router.probe", "Router probe selected sandbox", "router probe", state.SourceInference,
		argv(lit("router"), lit("probe"), field("sandbox")),
		formFields(req("Sandbox", "sandbox", sandboxIDPlaceholder)),
		formTitle("Router Probe"),
		selectedInitials(map[string]commandSelector{"sandbox": selectorSandbox}),
		runWithInitial(),
	),
	simpleCommand("cli.router.route.list", "Router route list", "route list", state.SourceInference, true, 32, "router", "route", "list"),
	formCommand("cli.router.route.add", "Router route add", "route add", state.SourceInference,
		nil,
		routeAddFields(),
		formTitle("Router Route Add"),
		withHandler(handlerRouterRouteAdd),
	),
	formCommand("cli.router.route.update", "Router route update", "route update", state.SourceInference,
		nil,
		routeUpdateFields(),
		formTitle("Router Route Update"),
		selectedRouteAlias(),
		withHandler(handlerRouterRouteUpdate),
	),
	formCommand("cli.router.route.remove", "Router route remove", "route remove", state.SourceInference,
		nil,
		formFields(req("Route alias", "alias", "noca/planning")),
		formTitle("Router Route Remove"),
		selectedRouteAlias(),
		withHandler(handlerRouterRouteRemove),
	),
	formCommand("cli.router.route.test", "Router route test selected", "route test", state.SourceInference,
		argv(lit("router"), lit("route"), lit("test"), field("alias")),
		formFields(req("Route alias", "alias", "noca/planning")),
		formTitle("Router Route Test"),
		runLabel("router route test"),
		selectedRouteAlias(),
		runWithInitial(),
	),
	simpleCommand("cli.router.provider.list", "Router provider list", "provider list", state.SourceInference, true, 32, "router", "provider", "list"),
	formCommand("cli.router.provider.create", "Router provider create", "provider create", state.SourceInference,
		nil,
		providerCreateFields(),
		formTitle("Router Provider Create"),
		withHandler(handlerProviderCreate),
	),
	formCommand("cli.router.provider.update", "Router provider update", "provider update", state.SourceInference,
		nil,
		providerUpdateFields(),
		formTitle("Router Provider Update"),
		selectedProviderName(),
		withHandler(handlerProviderUpdate),
	),
	formCommand("cli.router.provider.delete", "Router provider delete", "provider delete", state.SourceInference,
		nil,
		formFields(req("Provider", "name", "provider name")),
		formTitle("Router Provider Delete"),
		selectedProviderName(),
		withHandler(handlerProviderDelete),
	),
	formCommand("cli.router.provider.test", "Router provider test selected", "provider test", state.SourceInference,
		argv(lit("router"), lit("provider"), lit("test"), field("name")),
		formFields(req("Provider", "name", "provider name")),
		formTitle("Router Provider Test"),
		runLabel("router provider test"),
		selectedProviderName(),
		runWithInitial(),
	),

	simpleCommand("cli.sandbox.list", "Sandbox list", "sandbox list", state.SourceSandboxMgr, true, 32, "sandbox", "list"),
	formCommand("cli.sandbox.create", "Sandbox create", "sandbox create", state.SourceSandboxMgr,
		nil,
		sandboxCreateFields(),
		formTitle("Sandbox Create"),
		withHandler(handlerSandboxCreate),
	),
	{ID: "cli.sandbox.destroy", Label: "Sandbox destroy selected", Hint: "sandbox destroy", Handler: handlerSandboxDestroy},
	formCommand("cli.sandbox.status", "Sandbox status selected", "sandbox status", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("status"), field("target")),
		formFields(req("Target", "target", sandboxIDPlaceholder)),
		formTitle("Sandbox Status"),
		refresh(),
		selectedSandboxTarget(),
		runWithInitial(),
	),
	formCommand("cli.sandbox.info", "Sandbox info selected", "sandbox info", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("info"), field("target")),
		formFields(req("Target", "target", sandboxIDPlaceholder)),
		formTitle("Sandbox Info"),
		refresh(),
		limit(32),
		selectedSandboxTarget(),
		runWithInitial(),
	),
	formCommand("cli.sandbox.edit", "Sandbox edit selected", "sandbox edit", state.SourceSandboxMgr,
		argv(
			lit("sandbox"), lit("edit"), field("target"),
			optFlag("--parser", "parser", "on"),
			optFlag("--no-parser", "parser", "off"),
		),
		formFields(
			req("Sandbox", "target", sandboxIDPlaceholder),
			text("Parser", "parser", "leave blank|on|off"),
		),
		formTitle("Sandbox Edit"),
		refresh(),
		selectedSandboxTarget(),
	),
	formCommand("cli.sandbox.model.list", "Sandbox model list selected", "sandbox model --list", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("model"), field("target"), lit("--list")),
		formFields(req("Target", "target", sandboxIDPlaceholder)),
		formTitle("Sandbox Model List"),
		runLabel("sandbox model list"),
		refresh(),
		selectedSandboxTarget(),
		runWithInitial(),
	),
	formCommand("cli.sandbox.model.set", "Sandbox model set", "sandbox model --set", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("model"), field("target"), lit("--set"), field("set")),
		formFields(
			req("Sandbox", "target", sandboxIDPlaceholder),
			req("Alias mapping", "set", "noca/cua=nvidia/model"),
		),
		formTitle("Sandbox Model Set"),
		runLabel("sandbox model set"),
		refresh(),
		selectedSandboxTarget(),
	),
	formCommand("cli.sandbox.kill", "Sandbox kill selected", "sandbox kill", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("kill"), field("target")),
		formFields(req("Target", "target", sandboxIDPlaceholder)),
		formTitle("Sandbox Kill"),
		refresh(),
		selectedSandboxTarget(),
	),
	formCommand("cli.sandbox.link", "Sandbox link VM", "sandbox link", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("link"), field("sandbox"), field("vm")),
		formFields(
			req("Sandbox", "sandbox", sandboxIDPlaceholder),
			req("VM", "vm", vmNamePlaceholder),
		),
		formTitle("Sandbox Link"),
		refresh(),
		selectedSandboxAndVM(),
	),
	formCommand("cli.sandbox.unlink", "Sandbox unlink VM", "sandbox unlink", state.SourceSandboxMgr,
		argv(lit("sandbox"), lit("unlink"), field("sandbox")),
		formFields(
			req("Sandbox", "sandbox", sandboxIDPlaceholder),
		),
		formTitle("Sandbox Unlink"),
		refresh(),
		selectedInitials(map[string]commandSelector{"sandbox": selectorSandbox}),
	),
	{ID: "cli.sandbox.log", Label: "Sandbox log selected", Hint: "sandbox log", Handler: handlerSandboxLog},

	{ID: "target.select", Label: "Target select", Hint: "target select", Handler: handlerTargetSelect},
	formCommand(targetCreateCommandID, "Target create", "target create", state.SourceSandboxMgr,
		nil,
		targetCreateFields(),
		formTitle("Target Create"),
		selectedTargetCreate(),
		withHandler(handlerTargetCreate),
	),
	formCommand("target.destroy", "Target destroy", "target destroy", state.SourceSandboxMgr,
		nil,
		targetDestroyFields(),
		formTitle("Target Destroy"),
		selectedTargetDestroy(),
		withHandler(handlerTargetDestroy),
	),
	formCommand("target.edit", "Target edit", "target edit", state.SourceSandboxMgr,
		nil,
		targetEditFields(),
		formTitle("Target Edit"),
		selectedTargetEdit(),
		withHandler(handlerTargetEdit),
	),

	formCommand("cli.task.start", "Task start", "task start", state.SourceBridge,
		argv(),
		formFields(
			req("Target", "target", sandboxIDPlaceholder),
			req("Query", "query", "describe the task"),
			text("Run ID", "run_id", "optional; generated if blank"),
		),
		formTitle("Task Start"),
		selectedTaskTarget(),
		withHandler(handlerTaskStart),
	),
	formCommand("ui.task.run", "Run task", "task start", state.SourceBridge,
		argv(),
		formFields(
			req("Query", "query", "describe the task"),
		),
		formTitle("Run Task"),
		selectedTaskTarget(),
		withHandler(handlerTaskStart),
	),
	formCommand("cli.task.list", "Task list", "task list", state.SourceBridge,
		argv(lit("task"), lit("list"), field("target")),
		formFields(req("Target", "target", "target")),
		formTitle("task.list"),
		limit(32),
		selectedTaskTarget(),
		runWithInitial(),
	),
	formCommand("cli.task.stop", "Task stop", "task stop", state.SourceBridge,
		argv(lit("task"), lit("stop"), field("target"), lit(taskIDCLIFlag), field("task_id")),
		formFields(req("Target", "target", "target"), req(taskIDFieldLabel, "task_id", taskIDPlaceholder)),
		formTitle("task.stop"),
		selectedTaskTarget(),
	),
	formCommand("cli.task.status", "Task status", "task status", state.SourceBridge,
		argv(lit("task"), lit("status"), field("target"), lit(taskIDCLIFlag), field("task_id")),
		formFields(req("Target", "target", "target"), req(taskIDFieldLabel, "task_id", taskIDPlaceholder)),
		formTitle("task.status"),
		selectedTaskTarget(),
	),
	formCommand("cli.task.logs", "Task logs", "task logs", state.SourceBridge,
		argv(lit("task"), lit("logs"), field("target"), lit(taskIDCLIFlag), field("task_id")),
		formFields(req("Target", "target", "target"), req(taskIDFieldLabel, "task_id", taskIDPlaceholder)),
		formTitle("task.logs"),
		limit(32),
		selectedTaskTarget(),
	),
	formCommand("cli.task.destroy", "Task destroy", "task destroy", state.SourceBridge,
		argv(lit("task"), lit("destroy"), field("target"), lit(taskIDCLIFlag), field("task_id")),
		formFields(req("Target", "target", "target"), req(taskIDFieldLabel, "task_id", taskIDPlaceholder)),
		formTitle("task.destroy"),
		selectedTaskTarget(),
		refresh(),
	),

	simpleCommand("cli.vm.list", "VM list", "vm list", state.SourceSSH, true, 32, "vm", "list"),
	formCommand("cli.vm.create", "VM create (Multipass · local desktop sandbox)", "vm create", state.SourceSSH,
		nil,
		vmCreateFields(),
		formTitle("VM Create · Multipass"),
		withHandler(handlerVMCreate),
	),
	formCommand("cli.vm.add", "VM add (BYO · bring-your-own machine)", "vm add", state.SourceSSH,
		nil,
		vmAddFields(),
		formTitle("VM Add · BYO"),
		withHandler(handlerVMAdd),
	),
	formCommand("cli.vm.remove", "VM remove selected", "vm remove", state.SourceSSH,
		argv(lit("vm"), lit("remove"), field("name")),
		formFields(req("Name", "name", vmNamePlaceholder)),
		formTitle("VM Remove"),
		refresh(),
		selectedVMName(),
		runWithInitial(),
	),
	formCommand("cli.vm.destroy", "VM destroy", "vm destroy", state.SourceSSH,
		nil,
		formFields(req("Name", "name", vmNamePlaceholder)),
		formTitle("VM Destroy"),
		selectedVMName(),
		withHandler(handlerVMDown),
	),
	formCommand("cli.vm.test", "VM test", "vm test", state.SourceSSH,
		nil,
		formFields(req("Name", "name", vmNamePlaceholder)),
		formTitle("VM Test"),
		selectedVMName(),
		withHandler(handlerVMTest),
	),
	{ID: "cli.vm.dashboard", Label: "VM dashboard", Hint: "vm dashboard", Handler: handlerVMDashboard},
	formCommand("cli.vm.credentials", "VM credentials selected", "vm credentials", state.SourceSSH,
		argv(lit("vm"), lit("credentials"), field("name")),
		formFields(req("Name", "name", vmNamePlaceholder)),
		formTitle("VM Credentials"),
		limit(12),
		selectedVMName(),
		runWithInitial(),
	),
	{ID: "quit", Label: "Quit NOCA CLI", Hint: "q", Handler: handlerQuit},
}

func (m Model) dispatchCatalogCommand(id string) (tea.Model, tea.Cmd) {
	if id == setupOrchestratorCmdID {
		m.simplePath = []string{"setup wizard"}
		m.simpleRow = 1
		return m, nil
	}
	if id == routerSetupWizardCmdID {
		m.wizard = buildRouterSetupWizard(m.snap)
		m.hasWizard = true
		return m, m.wizard.Init()
	}
	spec, ok := commandByID(id)
	if !ok {
		return m.toastOnly("unmapped command: " + id), nil
	}
	return m.dispatchCommandSpec(spec, nil)
}

func (m Model) submitCommandForm(vals map[string]string) (tea.Model, tea.Cmd) {
	id := m.commandID
	m.commandID = ""
	spec, ok := commandByID(id)
	if !ok {
		return m.toastOnly("unhandled command form: " + id), nil
	}
	return m.dispatchCommandSpec(spec, vals)
}

func (m Model) dispatchCommandSpec(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd) {
	values := m.commandInitialValues(spec)
	for key, value := range vals {
		values[key] = value
	}
	if vals == nil && len(spec.Fields) > 0 {
		if spec.RunWithInitial && requiredFieldsFilled(spec.Fields, values) {
			return m.runCommandSpec(spec, values)
		}
		return m.openCommandForm(spec.ID, spec.formTitle(), m.fieldsForCommand(spec, values))
	}
	if spec.Handler != handlerNone {
		return m.dispatchCommandHandler(spec, values)
	}
	return m.runCommandSpec(spec, values)
}

func (m Model) dispatchCommandHandler(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd) {
	if model, cmd, handled := m.dispatchNavigationHandler(spec); handled {
		return model, cmd
	}
	if model, cmd, handled := m.dispatchRouterHandler(spec, vals); handled {
		return model, cmd
	}
	if model, cmd, handled := m.dispatchProviderHandler(spec, vals); handled {
		return model, cmd
	}
	if model, cmd, handled := m.dispatchTargetHandler(spec, vals); handled {
		return model, cmd
	}
	if model, cmd, handled := m.dispatchTaskHandler(spec, vals); handled {
		return model, cmd
	}
	if model, cmd, handled := m.dispatchVMHandler(spec, vals); handled {
		return model, cmd
	}
	return m.toastOnly("unhandled command handler: " + string(spec.Handler)), nil
}
func (m Model) runCommandSpec(spec commandSpec, vals map[string]string) (tea.Model, tea.Cmd) {
	args := commandArgs(spec, vals)
	if len(args) == 0 {
		return m.toastOnly("command has no CLI args: " + spec.ID), nil
	}
	label := spec.RunLabel
	if strings.TrimSpace(label) == "" {
		label = strings.Join(args, " ")
	}
	return m.runCLI(label, args, spec.Source, spec.RefreshAfter, spec.OutputLimit)
}

func (m Model) fieldsForCommand(spec commandSpec, values map[string]string) []ui.Field {
	fields := make([]ui.Field, len(spec.Fields))
	copy(fields, spec.Fields)
	m.applyDynamicCommandFields(spec.ID, fields)
	for i := range fields {
		if value := strings.TrimSpace(values[fields[i].Key]); value != "" {
			if len(fields[i].Options) == 0 || stringInSlice(value, fields[i].Options) {
				fields[i].Initial = value
			}
		}
	}
	return fields
}

func stringInSlice(value string, values []string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func (m Model) commandInitialValues(spec commandSpec) map[string]string {
	values := map[string]string{}
	for key, selector := range spec.DynamicInitial {
		if value := m.selectedValue(selector); value != "" {
			values[key] = value
		}
	}
	m.applyTargetCommandDefaults(spec.ID, values)
	return values
}

func (m Model) selectedValue(selector commandSelector) string {
	switch selector {
	case selectorSandbox:
		return m.selectedSandboxID()
	case selectorVM:
		return m.byovm.SelectedVMID()
	case selectorUnlinkedSandbox:
		return firstString(m.unlinkedSandboxOptions())
	case selectorUnlinkedVM:
		return firstString(m.unlinkedVMOptions())
	case selectorTargetSandbox:
		return m.selectedTargetSandboxID()
	case selectorTargetVM:
		return m.selectedTargetVMID()
	case selectorTaskTarget:
		if id := m.selectedTargetSandboxID(); id != "" {
			return id
		}
		return m.selectedSandboxID()
	case selectorRoute:
		return m.inference.SelectedRouteAlias()
	case selectorProvider:
		return m.inference.SelectedProviderName()
	default:
		return ""
	}
}

func commandArgs(spec commandSpec, vals map[string]string) []string {
	args := make([]string, 0, len(spec.Args))
	for _, arg := range spec.Args {
		value := arg.value
		if arg.field != "" {
			value = strings.TrimSpace(vals[arg.field])
		}
		if arg.flagOnlyMatch != "" {
			if strings.EqualFold(value, arg.flagOnlyMatch) {
				args = append(args, arg.flag)
			}
			continue
		}
		if arg.optional && value == "" {
			continue
		}
		if arg.flag != "" {
			args = append(args, arg.flag)
		}
		if value != "" {
			args = append(args, value)
		}
	}
	return args
}

func requiredFieldsFilled(fields []ui.Field, vals map[string]string) bool {
	for _, field := range fields {
		if field.Required && strings.TrimSpace(vals[field.Key]) == "" {
			return false
		}
	}
	return true
}

func (s commandSpec) formTitle() string {
	if strings.TrimSpace(s.FormTitle) != "" {
		return s.FormTitle
	}
	return s.Label
}

func (m Model) openCommandForm(id, title string, fields []ui.Field) (tea.Model, tea.Cmd) {
	m.commandID = id
	m.commandForm = ui.NewForm(title, fields)
	return m, m.commandForm.Init()
}

func (m Model) runCLI(label string, args []string, source state.LogSource, refresh bool, outputLimit int) (tea.Model, tea.Cmd) {
	id := strings.ReplaceAll(label, " ", ".")
	m.runtime.RunOperation(state.Operation{
		ID:             id,
		Args:           args,
		Source:         source,
		StartMessage:   label + requestedSuffix,
		SuccessMessage: label + " completed",
		ErrorMessage:   label + " failed",
		RefreshAfter:   refresh,
		LogOutput:      true,
		OutputLimit:    outputLimit,
	})
	return m.toastOnly(label + requestedSuffix), nil
}

func (m Model) toastOnly(msg string) Model {
	m.toast = msg
	m.toastTS = time.Now()
	return m
}

func (m Model) selectedSandboxID() string {
	if id := m.sandboxes.SelectedSandboxID(); id != "" {
		return id
	}
	return ""
}

func keyMsg(key string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
}
