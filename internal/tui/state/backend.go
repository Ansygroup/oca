// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"time"
)

// lifecycleBackend is the runtime's private CLI boundary. Production uses
// CLIBackend; tests can inject a fake from this package.
type lifecycleBackend interface {
	Refresh(context.Context) (LifecycleSnapshot, error)
	RunOperation(context.Context, Operation, ProgressFunc) (OperationResult, error)
}

type ProgressFunc func(string)

type LifecycleSnapshot struct {
	Sandboxes    []Sandbox
	BYOVMs       []BYOVM
	Bindings     []Binding
	Providers    []Provider
	Routes       []Route
	Metrics      []InferenceMetric
	RouteMetrics map[string][]InferenceMetric
	Recent       []RecentRequest
	Config       []ConfigNode
	// ActiveTasks reports harness tasks that are currently in flight on a
	// sandbox target, as observed by the CLI. It lets the runtime re-attach
	// to tasks that outlive a TUI session (the harness runs detached), so a
	// running task is still visible after the TUI restarts.
	ActiveTasks  []ActiveTaskInfo
	Gateway      string
	Router       string
	AuthStatus   string
	RouterHealth string
	Build        string
}

// ActiveTaskInfo identifies a harness task that is currently active on a
// sandbox target. State is the raw harness state (e.g. starting, running,
// awaiting_feedback, paused).
type ActiveTaskInfo struct {
	SandboxID string
	TaskID    string
	State     string
	Query     string
}

type SandboxCreateRequest struct {
	Name   string
	Region string
	Image  string
	BYOVM  string
	Lite   bool
}

type SandboxEditRequest struct {
	Lite string
	// Parser toggles the sandbox agent's parser via the CLI's bool
	// --parser / --no-parser flags. "on" enables, "off" disables, "" leaves
	// the current state alone. cmd/sandbox.go currently requires a parser
	// change for any sandbox edit to succeed.
	Parser string
}

type SandboxCreateResult struct {
	ID               string
	Name             string
	Region           string
	Image            string
	Gateway          string
	State            SandboxState
	OpenShellVersion string
	CreatedAt        time.Time
}

type VMCreateRequest struct {
	Name   string
	Image  string
	CPUs   int
	Memory string
	Disk   string
}

type VMAddRequest struct {
	Kind         string
	Name         string
	Host         string
	Port         int
	User         string
	Password     string
	OS           string
	InstanceName string
}

type VMResult struct {
	ID        string
	Name      string
	Host      string
	Port      int
	User      string
	Kind      string
	Status    string
	OS        string
	UpdatedAt time.Time
}

type TaskRunRequest struct {
	RunID     string
	SandboxID string
	Prompt    string
}
