// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type OperationKind string

const (
	nameFlagArgument   = "--name"
	taskIDFlagArgument = "--task-id"

	OperationSimple         OperationKind = "simple"
	OperationSandboxCreate  OperationKind = "sandbox.create"
	OperationSandboxDestroy OperationKind = "sandbox.destroy"
	OperationSandboxLink    OperationKind = "sandbox.link"
	OperationSandboxUnlink  OperationKind = "sandbox.unlink"
	OperationVMCreate       OperationKind = "vm.create"
	OperationVMAdd          OperationKind = "vm.add"
	OperationVMTest         OperationKind = "vm.test"
	OperationVMDown         OperationKind = "vm.down"
	OperationVMRemove       OperationKind = "vm.remove"
	OperationVMDashboard    OperationKind = "vm.dashboard"
	OperationTaskStart      OperationKind = "task.start"
	OperationTaskStatus     OperationKind = "task.status"
	OperationTaskStop       OperationKind = "task.stop"
	OperationTaskDestroy    OperationKind = "task.destroy"
)

type OperationStep struct {
	Args  []string
	JSON  bool
	Stdin string
}

// Operation describes a CLI-backed TUI command. Simple commands only need
// Args, messages, and RefreshAfter. Rich workflows use the same operation
// runner, then map the result into optimistic TUI state.
type Operation struct {
	ID             string
	Kind           OperationKind
	Args           []string
	Steps          []OperationStep
	JSON           bool
	Stdin          string
	Source         LogSource
	Fields         map[string]string
	StartMessage   string
	SuccessMessage string
	ErrorMessage   string
	RefreshAfter   bool
	LogOutput      bool
	StreamOutput   bool
	OutputLimit    int
}

type OperationResult struct {
	Output []byte
}

func (op Operation) EffectiveSteps() []OperationStep {
	if len(op.Steps) > 0 {
		return append([]OperationStep{}, op.Steps...)
	}
	return []OperationStep{{Args: append([]string{}, op.Args...), JSON: op.JSON, Stdin: op.Stdin}}
}

// RunOperation starts a simple operation asynchronously. Rich workflows call
// runOperation directly so they can update optimistic state and decode results.
func (s *Runtime) RunOperation(op Operation) {
	op = normalizeOperation(op)
	if s.backend == nil {
		s.backendUnavailable(op.Source, op.ID)
		return
	}
	if op.StartMessage != "" {
		s.appendLogAsync(LogInfo, op.Source, op.StartMessage, copyLogFields(op.Fields))
	}
	go s.runOperationLive(op)
}

func (s *Runtime) runOperationLive(op Operation) {
	ctx := s.lifecycleContext()
	result, err := s.runOperation(ctx, op)
	if err != nil {
		s.logOperationError(op, err)
		return
	}
	s.finishOperation(ctx, op, result)
}

func (s *Runtime) runOperation(ctx context.Context, op Operation) (OperationResult, error) {
	op = normalizeOperation(op)
	return s.backend.RunOperation(ctx, op, func(msg string) {
		s.captureOperationProgress(op, msg)
		s.appendLogAsync(LogInfo, op.Source, msg, copyLogFields(op.Fields))
	})
}

func (s *Runtime) finishOperation(ctx context.Context, op Operation, result OperationResult) {
	s.captureOperationProgress(op, string(result.Output))
	if op.LogOutput {
		s.logOperationOutput(op, result)
	}
	if op.SuccessMessage != "" {
		s.appendLogAsync(LogInfo, op.Source, op.SuccessMessage, copyLogFields(op.Fields))
	}
	if op.RefreshAfter {
		s.refreshOnce(ctx)
	}
}

func (s *Runtime) logOperationError(op Operation, err error) {
	msg := op.ErrorMessage
	if msg == "" {
		msg = op.ID + " failed"
	}
	s.appendLogAsync(LogError, op.Source, msg+": "+summarizeLifecycleError(err), copyLogFields(op.Fields))
}

func (s *Runtime) logOperationOutput(op Operation, result OperationResult) {
	output := strings.TrimSpace(string(result.Output))
	if output == "" {
		return
	}
	limit := op.OutputLimit
	if limit <= 0 {
		limit = 24
	}
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if i >= limit {
			s.appendLogAsync(LogInfo, op.Source, fmt.Sprintf("%s output truncated after %d lines", op.ID, limit), copyLogFields(op.Fields))
			return
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			s.appendLogAsync(LogInfo, op.Source, trimmed, copyLogFields(op.Fields))
		}
	}
}

func (s *Runtime) captureOperationProgress(op Operation, text string) {
	if op.Kind != OperationVMDashboard {
		return
	}
	url := firstDashboardURL(text)
	if url == "" {
		return
	}
	s.enqueue(func() {
		s.snap.VMDashboardURL = url
	})
}

func normalizeOperation(op Operation) Operation {
	if op.Source == "" {
		op.Source = SourceCLI
	}
	if op.Kind == "" {
		op.Kind = OperationSimple
	}
	if strings.TrimSpace(op.ID) == "" {
		op.ID = string(op.Kind)
		if op.ID == "" || op.ID == string(OperationSimple) {
			op.ID = strings.Join(op.Args, " ")
		}
	}
	op.ID = strings.TrimSpace(op.ID)
	return op
}

func copyLogFields(fields map[string]string) map[string]string {
	return redactSensitiveFields(fields)
}

func decodeOperationJSON(result OperationResult, out any, op Operation) error {
	data := bytes.TrimSpace(result.Output)
	if err := json.Unmarshal(data, out); err == nil {
		return nil
	}
	for i, b := range data {
		if b != '{' && b != '[' {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(data[i:]))
		if err := decoder.Decode(out); err == nil {
			return nil
		}
	}
	return fmt.Errorf("decode %s JSON: %s", op.ID, strings.TrimSpace(string(result.Output)))
}

func sandboxCreateOperation(req SandboxCreateRequest) Operation {
	args := []string{"sandbox", "create"}
	if name := resourceName(req.Name); name != "" {
		args = append(args, nameFlagArgument, name)
	}
	if byovm := strings.TrimSpace(req.BYOVM); byovm != "" {
		args = append(args, "--byovm", byovm)
	}
	if req.Lite {
		args = append(args, "--lite")
	}
	return Operation{
		ID:           "sandbox.create",
		Kind:         OperationSandboxCreate,
		Args:         args,
		JSON:         true,
		Source:       SourceSandboxMgr,
		ErrorMessage: "sandbox create failed",
	}
}

func sandboxDestroyOperation(id string) Operation {
	return Operation{
		ID:             "sandbox.destroy",
		Kind:           OperationSandboxDestroy,
		Args:           []string{"sandbox", "destroy", id},
		JSON:           true,
		Source:         SourceSandboxMgr,
		Fields:         map[string]string{"sbx": id},
		SuccessMessage: "sandbox destroyed from TUI",
		ErrorMessage:   "sandbox destroy failed",
		RefreshAfter:   true,
	}
}

func sandboxEditOperation(id string, req SandboxEditRequest) Operation {
	args := []string{"sandbox", "edit", id}
	if lite := strings.TrimSpace(req.Lite); lite != "" {
		args = append(args, "--lite", lite)
	}
	switch strings.ToLower(strings.TrimSpace(req.Parser)) {
	case "on":
		args = append(args, "--parser")
	case "off":
		args = append(args, "--no-parser")
	}
	return Operation{
		ID:             "sandbox.edit",
		Args:           args,
		Source:         SourceSandboxMgr,
		Fields:         map[string]string{"sbx": id},
		StartMessage:   "sandbox edit requested from TUI",
		SuccessMessage: "sandbox edit completed",
		ErrorMessage:   "sandbox edit failed",
		RefreshAfter:   true,
	}
}

func sandboxLinkOperation(sandboxID, vmID string, role BindingRole) Operation {
	return Operation{
		ID:           "sandbox.link",
		Kind:         OperationSandboxLink,
		Args:         []string{"sandbox", "link", sandboxID, vmID},
		Source:       SourceSandboxMgr,
		Fields:       map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role)},
		ErrorMessage: "link operation failed",
		RefreshAfter: true,
	}
}

func sandboxUnlinkOperation(sandboxID, vmID string, role BindingRole) Operation {
	return Operation{
		ID:           "sandbox.unlink",
		Kind:         OperationSandboxUnlink,
		Args:         []string{"sandbox", "unlink", sandboxID},
		Source:       SourceSandboxMgr,
		Fields:       map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role)},
		ErrorMessage: "unlink failed",
		RefreshAfter: true,
	}
}

func sandboxLogOperation(id string, tail int) Operation {
	if tail <= 0 {
		tail = 80
	}
	return Operation{
		ID:             "sandbox.log",
		Args:           []string{"sandbox", "log", id, "--tail", strconv.Itoa(tail)},
		Source:         SourceSandboxMgr,
		Fields:         map[string]string{"sbx": id},
		StartMessage:   "sandbox log requested from TUI",
		SuccessMessage: "sandbox log refreshed",
		ErrorMessage:   "sandbox log failed",
		LogOutput:      true,
		OutputLimit:    tail,
	}
}

func vmCreateOperation(_ VMCreateRequest) Operation {
	return Operation{
		ID:           "vm.create",
		Kind:         OperationVMCreate,
		Args:         []string{"vm", "create"},
		JSON:         true,
		Source:       SourceSSH,
		ErrorMessage: "vm create failed",
	}
}

func vmAddOperation(req VMAddRequest) (Operation, error) {
	args, err := vmAddArgs(req)
	if err != nil {
		return Operation{}, err
	}
	return Operation{
		ID:           "vm.add",
		Kind:         OperationVMAdd,
		Args:         args,
		Stdin:        req.Password + "\n",
		JSON:         true,
		Source:       SourceSSH,
		ErrorMessage: "vm add failed",
	}, nil
}

func vmTestOperation(id string) Operation {
	return Operation{
		ID:           "vm.test",
		Kind:         OperationVMTest,
		Args:         []string{"vm", "test", id},
		JSON:         true,
		Source:       SourceSSH,
		Fields:       map[string]string{"vm": id},
		ErrorMessage: "vm test failed",
	}
}

func vmDownOperation(id string) Operation {
	return Operation{
		ID:           "vm.down",
		Kind:         OperationVMDown,
		Args:         []string{"vm", "destroy", id},
		JSON:         true,
		Source:       SourceSSH,
		Fields:       map[string]string{"vm": id},
		ErrorMessage: "vm destroy failed",
		RefreshAfter: true,
	}
}

func vmListOperation() Operation {
	return Operation{
		ID:             "vm.list",
		Args:           []string{"vm", "list"},
		Source:         SourceSSH,
		StartMessage:   "vm list requested from TUI",
		SuccessMessage: "vm list completed",
		ErrorMessage:   "vm list failed",
		RefreshAfter:   true,
		LogOutput:      true,
		OutputLimit:    32,
	}
}

func vmRemoveOperation(id string) Operation {
	return Operation{
		ID:             "vm.remove",
		Kind:           OperationVMRemove,
		Args:           []string{"vm", "remove", id},
		Source:         SourceSSH,
		Fields:         map[string]string{"vm": id},
		StartMessage:   "vm remove requested from TUI",
		SuccessMessage: "vm remove completed",
		ErrorMessage:   "vm remove failed",
		RefreshAfter:   true,
		LogOutput:      true,
		OutputLimit:    8,
	}
}

func vmDashboardOperation() Operation {
	return Operation{
		ID:           "vm.dashboard",
		Kind:         OperationVMDashboard,
		Args:         []string{"vm", "dashboard"},
		Source:       SourceSSH,
		StartMessage: "vm dashboard requested from TUI",
		ErrorMessage: "vm dashboard failed",
		LogOutput:    true,
		StreamOutput: true,
		OutputLimit:  8,
	}
}

func routerProviderCreateOperation(name, providerType, baseURL, apiKeyEnv string) Operation {
	args := []string{"router", "provider", "create", nameFlagArgument, name, "--type", providerType}
	if baseURL = strings.TrimSpace(baseURL); baseURL != "" {
		args = append(args, "--base-url", baseURL)
	}
	if apiKeyEnv = strings.TrimSpace(apiKeyEnv); apiKeyEnv != "" {
		args = append(args, "--api-key-env", apiKeyEnv, "--from-existing")
	}
	return routerOperation("router.provider.create", args, "provider add failed", "provider added from TUI", map[string]string{"provider": name}, true)
}

func routerProviderUpdateOperation(name, providerType, baseURL, apiKeyEnv string) Operation {
	args := []string{"router", "provider", "update", name}
	if providerType = strings.TrimSpace(providerType); providerType != "" {
		args = append(args, "--type", providerType)
	}
	if baseURL = strings.TrimSpace(baseURL); baseURL != "" {
		args = append(args, "--base-url", baseURL)
	}
	if apiKeyEnv = strings.TrimSpace(apiKeyEnv); apiKeyEnv != "" {
		args = append(args, "--api-key-env", apiKeyEnv)
	}
	return routerOperation("router.provider.update", args, "provider update failed", "", map[string]string{"provider": name}, true)
}

func routerProviderRemoveOperation(name string) Operation {
	return routerOperation("router.provider.delete", []string{"router", "provider", "delete", name}, "provider remove failed", "", map[string]string{"provider": name}, true)
}

func routerProviderTestOperation(name string) Operation {
	return routerOperation("router.provider.test", []string{"router", "provider", "test", name}, "provider test failed", "provider test succeeded", map[string]string{"provider": name}, false)
}

func routerRouteAddOperation(alias string, provider ProviderKind, model, capability string, timeoutSec int) Operation {
	args := routeMutationArgs("router", "route", "add", "--alias", alias, "--provider", string(provider), "--model", model, "--capability", capability, "--timeout", strconv.Itoa(timeoutSec))
	return routerOperation("router.route.add", args, "route add failed", "", map[string]string{"route": alias}, true)
}

func routerRouteUpdateOperation(oldAlias, alias string, provider ProviderKind, model, capability string, timeoutSec int) Operation {
	args := routeMutationArgs("router", "route", "update", oldAlias, "--alias", alias, "--provider", string(provider), "--model", model, "--capability", capability, "--timeout", strconv.Itoa(timeoutSec))
	return routerOperation("router.route.update", args, "route update failed", "", map[string]string{"route": oldAlias}, true)
}

func routerRouteRemoveOperation(alias string) Operation {
	return routerOperation("router.route.remove", []string{"router", "route", "remove", alias}, "route remove failed", "", map[string]string{"route": alias}, true)
}

func routerRouteTestOperation(alias string) Operation {
	return routerOperation("router.route.test", []string{"router", "route", "test", alias}, "route test failed", "route test succeeded", map[string]string{"route": alias}, true)
}

func routerActionOperation(action string) Operation {
	if action == "restart" {
		return routerOperation("router.restart", []string{"router", "restart"}, "router restart failed", "router restart completed", nil, true)
	}
	return routerOperation("router."+action, []string{"router", action}, "router "+action+" failed", "router "+action+" completed", nil, true)
}

func routerOperation(id string, args []string, errMsg, okMsg string, fields map[string]string, refresh bool) Operation {
	return Operation{
		ID:             id,
		Kind:           OperationSimple,
		Args:           args,
		Source:         SourceInference,
		Fields:         fields,
		ErrorMessage:   errMsg,
		SuccessMessage: okMsg,
		RefreshAfter:   refresh,
	}
}

func taskStartOperation(req TaskRunRequest) Operation {
	args := []string{"task", "start", req.SandboxID, taskIDFlagArgument, req.RunID, "--query", req.Prompt}
	return Operation{
		ID:           "task.start",
		Kind:         OperationTaskStart,
		Args:         args,
		Source:       SourceBridge,
		Fields:       map[string]string{"sbx": req.SandboxID, "task_id": req.RunID},
		ErrorMessage: "task failed",
		StreamOutput: true,
	}
}

func taskStatusOperation(sandboxID, runID string) Operation {
	return Operation{
		ID:     "task.status",
		Kind:   OperationTaskStatus,
		Args:   []string{"task", "status", sandboxID, taskIDFlagArgument, runID},
		JSON:   true,
		Source: SourceBridge,
		Fields: map[string]string{"sbx": sandboxID, "task_id": runID},
	}
}

func taskStopOperation(sandboxID, runID string) Operation {
	return Operation{
		ID:           "task.stop",
		Kind:         OperationTaskStop,
		Args:         []string{"task", "stop", sandboxID, taskIDFlagArgument, runID},
		Source:       SourceBridge,
		Fields:       map[string]string{"sbx": sandboxID, "task_id": runID},
		ErrorMessage: "task stop failed",
	}
}

func taskDestroyOperation(sandboxID, runID string) Operation {
	return Operation{
		ID:           "task.destroy",
		Kind:         OperationTaskDestroy,
		Args:         []string{"task", "destroy", sandboxID, taskIDFlagArgument, runID},
		Source:       SourceBridge,
		Fields:       map[string]string{"sbx": sandboxID, "task_id": runID},
		ErrorMessage: "task destroy failed",
	}
}

type operationSandboxCreateResponse struct {
	Sandbox operationSandboxRecord `json:"sandbox"`
}

type operationSandboxRecord struct {
	ID               string    `json:"id"`
	State            string    `json:"state"`
	SandboxPackage   string    `json:"sandbox_package"`
	OpenShellVersion string    `json:"openshell_version"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type operationVMActionResponse struct {
	VM operationVMRecord `json:"vm"`
}

type operationVMTestResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type operationVMRecord struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	DisplayName string    `json:"display_name"`
	Address     string    `json:"address"`
	Port        int       `json:"port"`
	Username    string    `json:"username"`
	OS          string    `json:"os"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func sandboxCreateResultFromOperation(record operationSandboxRecord, req SandboxCreateRequest) SandboxCreateResult {
	return SandboxCreateResult{
		ID:               record.ID,
		Name:             firstNonEmpty(record.ID, req.Name),
		Region:           firstNonEmpty(req.Region, "local"),
		Image:            firstNonEmpty(record.SandboxPackage, req.Image, "managed"),
		Gateway:          "openshell",
		State:            sandboxStateFromCLI(record.State),
		OpenShellVersion: record.OpenShellVersion,
		CreatedAt:        firstTime(record.CreatedAt, record.UpdatedAt),
	}
}

func vmResultFromOperation(record operationVMRecord) VMResult {
	return VMResult{
		ID:        firstNonEmpty(record.ID, record.DisplayName),
		Name:      firstNonEmpty(record.DisplayName, record.ID),
		Host:      record.Address,
		Port:      vmPort(record.Port),
		User:      record.Username,
		Kind:      record.Kind,
		Status:    record.Status,
		OS:        record.OS,
		UpdatedAt: firstTime(record.UpdatedAt, record.CreatedAt),
	}
}

func sandboxStateFromCLI(raw string) SandboxState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ready", "running", "created", "":
		return SandboxReady
	case "pulling":
		return SandboxPulling
	case "bootstrapping":
		return SandboxBootstrapping
	case "destroying":
		return SandboxDestroying
	case "failed", "missing":
		return SandboxFailed
	default:
		return SandboxProvisioning
	}
}

func vmAddArgs(req VMAddRequest) ([]string, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "byovm"
	}
	if kind != "byovm" && kind != "multipass" {
		return nil, fmt.Errorf("invalid vm kind %q", req.Kind)
	}
	name := strings.TrimSpace(req.Name)
	user := strings.TrimSpace(req.User)
	password := strings.TrimSpace(req.Password)
	if name == "" || user == "" || password == "" {
		return nil, errors.New("name, user, and password are required")
	}
	args := []string{"vm", "add", "--kind", kind, nameFlagArgument, name, "--user", user, "--password-stdin"}
	if req.Port > 0 {
		args = append(args, "--port", strconv.Itoa(req.Port))
	}
	if osName := strings.TrimSpace(req.OS); osName != "" {
		args = append(args, "--os", osName)
	}
	switch kind {
	case "byovm":
		host := strings.TrimSpace(req.Host)
		if host == "" {
			return nil, errors.New("name, host, user, and password are required")
		}
		args = append(args, "--host", host)
	case "multipass":
		instance := strings.TrimSpace(req.InstanceName)
		if instance == "" {
			return nil, errors.New("name, multipass instance, user, and password are required")
		}
		args = append(args, "--instance", instance)
	}
	return args, nil
}

func routeMutationArgs(values ...string) []string {
	args := make([]string, 0, len(values))
	for i := 0; i < len(values); i++ {
		if strings.TrimSpace(values[i]) == "" {
			if i > 0 && strings.HasPrefix(values[i-1], "--") {
				args = args[:len(args)-1]
			}
			continue
		}
		args = append(args, values[i])
	}
	return args
}

var invalidResourceName = regexp.MustCompile(`[^a-z0-9-]+`)
var dashboardURLPattern = regexp.MustCompile(`https?://\S+`)

func firstDashboardURL(text string) string {
	match := dashboardURLPattern.FindString(text)
	return strings.TrimRight(match, ".,);]")
}

func resourceName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = invalidResourceName.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	return name
}

func vmPort(port int) int {
	if port == 0 {
		return 22
	}
	return port
}

func firstTime(values ...time.Time) time.Time {
	for _, value := range values {
		if !value.IsZero() {
			return value
		}
	}
	return time.Now().UTC()
}
