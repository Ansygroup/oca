// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package state owns the runtime snapshot model for the NOCA CLI TUI.
// The Runtime (see runtime.go) runs a background goroutine that
// advances state on a tick and publishes immutable Snapshots to subscribers.
package state

import "time"

// SandboxState represents the lifecycle state of a managed sandbox.
type SandboxState string

const (
	SandboxProvisioning  SandboxState = "provisioning"
	SandboxPulling       SandboxState = "pulling"
	SandboxBootstrapping SandboxState = "bootstrapping"
	SandboxReady         SandboxState = "ready"
	SandboxFailed        SandboxState = "failed"
	SandboxDestroying    SandboxState = "destroying"
)

// TaskStatus is the status of an autonomous task run.
type TaskStatus string

const (
	TaskQueued    TaskStatus = "queued"
	TaskRunning   TaskStatus = "running"
	TaskPlanning  TaskStatus = "planning"
	TaskExecuting TaskStatus = "executing"
	TaskDone      TaskStatus = "done"
	TaskFailed    TaskStatus = "failed"
	TaskTimeout   TaskStatus = "timeout"
	TaskCanceled  TaskStatus = "canceled"
)

// AgentState is the BYOVM agent install state.
type AgentState string

const (
	AgentMissing    AgentState = "missing"
	AgentInstalling AgentState = "installing"
	AgentInstalled  AgentState = "installed"
	AgentRemoving   AgentState = "removing"
	AgentFailed     AgentState = "failed"
)

// SSHState is the BYOVM SSH reachability.
type SSHState string

const (
	SSHUp      SSHState = "up"
	SSHDown    SSHState = "down"
	SSHUnknown SSHState = "unknown"
	SSHTesting SSHState = "testing"
)

// ProviderKind identifies an inference provider type.
type ProviderKind string

const (
	ProviderNVIDIA    ProviderKind = "nvidia"
	ProviderAnthropic ProviderKind = "anthropic"
	ProviderOpenAI    ProviderKind = "openai"
	ProviderLocal     ProviderKind = "local"
)

// BindingRole is the capability a VM provides to a sandbox.
type BindingRole string

const (
	RoleTerminal BindingRole = "terminal"
	RoleBrowser  BindingRole = "browser"
	RoleCUA      BindingRole = "cua"
)

// BindingStatus is the health of a sandbox↔VM binding.
type BindingStatus string

const (
	BindingActive  BindingStatus = "active"
	BindingPending BindingStatus = "pending"
	BindingError   BindingStatus = "error"
)

// Binding connects a sandbox to a VM with a specific capability role.
// The tuple (SandboxID, VMID, Role) is unique. A single (sbx, vm) pair
// MAY have multiple bindings with different roles.
type Binding struct {
	SandboxID string
	VMID      string
	Role      BindingRole
	Since     time.Time
	Status    BindingStatus
}

// LogLevel is a structured log level.
type LogLevel string

const (
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

// LogSource identifies which CLI subsystem a log line came from.
type LogSource string

const (
	SourceCLI        LogSource = "cli"
	SourceBridge     LogSource = "bridge"
	SourceSandboxMgr LogSource = "sandbox-mgr"
	SourceSSH        LogSource = "ssh"
	SourceInference  LogSource = "inference"
)

// Sandbox is a managed sandbox target.
type Sandbox struct {
	ID           string
	Name         string
	Interface    string
	Region       string
	Image        string
	Gateway      string
	State        SandboxState
	LastError    string
	AgentVersion string
	VCPUs        int
	RAMGi        int
	DiskGi       int
	BridgePort   int
	CreatedAt    time.Time
	ActiveTasks  int
	StateEntered time.Time

	// BoundVMs is derived on each tick from Snapshot.Bindings.
	BoundVMs []Binding
}

// BYOVM is an external VM target managed via SSH.
type BYOVM struct {
	ID           string
	Name         string
	Host         string
	Port         int
	User         string
	KeyPath      string
	Jump         string
	SSH          SSHState
	Agent        AgentState
	LastError    string
	Caps         []string
	LastSeen     time.Time
	StateEntered time.Time

	// BoundSandboxes is derived on each tick from Snapshot.Bindings.
	BoundSandboxes []Binding
}

// HasCap reports whether the VM advertises the given capability string
// (e.g. "terminal_use", "browser_use", "computer_use").
func (v BYOVM) HasCap(cap string) bool {
	for _, c := range v.Caps {
		if c == cap {
			return true
		}
	}
	return false
}

// Task is one autonomous task run.
type Task struct {
	RunID        string
	SandboxID    string
	Status       TaskStatus
	Phase        string
	CreatedAt    time.Time
	StartedAt    *time.Time
	EndedAt      *time.Time
	DurationMS   int
	ExitCode     int
	EventCounter int
	IsBYOVM      bool
}

// BridgeEvent is a single NDJSON event emitted by the bridge.
type BridgeEvent struct {
	EventID   string
	RunID     string
	Timestamp time.Time
	Phase     string
	Kind      string
	Payload   map[string]any
	Terminal  bool
	ExitCode  int
}

// Provider is an inference provider configuration + live metrics.
type Provider struct {
	ID        ProviderKind
	Name      string
	Type      string
	Endpoint  string
	KeyLabel  string
	Status    string
	Models    []string
	P50ms     int
	ReqPerSec float64
	ErrRate   float64
}

// Route is a model-alias → provider/model routing entry.
type Route struct {
	Alias      string
	ProviderID ProviderKind
	Model      string
	Capability string
	TimeoutSec int
}

// NewProvider describes a provider to create as part of an atomic SetupRoute.
type NewProvider struct {
	Name      string
	Type      string
	BaseURL   string
	APIKeyEnv string
}

// InferenceMetric is one sample in the router's rolling time-series.
type InferenceMetric struct {
	Time time.Time
	ReqS float64
	P50  float64
	Err  float64
}

// RecentRequest is an entry in the router's recent-requests ring.
type RecentRequest struct {
	Time   time.Time
	Method string
	Path   string
	Alias  string
	Model  string
	LatMS  int
	Status string
}

// LogLine is one entry in the bounded log ring.
type LogLine struct {
	Time   time.Time
	Level  LogLevel
	Source LogSource
	RunID  string
	Msg    string
	Fields map[string]string
}

// ConfigNode is one entry in the effective-config tree used by Settings > Config.
type ConfigNode struct {
	Key      string
	Value    string
	Origin   string
	Children []ConfigNode
}

// Credential is one Auth manager credential entry.
type Credential struct {
	ID          string
	Name        string
	Provider    string
	Masked      string
	Origin      string
	Status      string
	LastChecked time.Time
}

// Segment is one detected GUI segment for the segmenter debug view.
type Segment struct {
	ID    string
	Class string
	Label string
	X, Y  int
	W, H  int
}

// Snapshot is an immutable, point-in-time view of TUI state.
// The runtime publishes one of these to every subscriber on each tick.
type Snapshot struct {
	Now                time.Time
	Sandboxes          []Sandbox
	BYOVMs             []BYOVM
	Tasks              []Task
	Providers          []Provider
	Routes             []Route
	Metrics            []InferenceMetric
	RouteMetrics       map[string][]InferenceMetric
	Recent             []RecentRequest
	Logs               []LogLine
	VMDashboardURL     string
	Credentials        []Credential
	Config             []ConfigNode
	Segments           []Segment
	Bindings           []Binding
	AuthStatus         string
	Gateway            string
	RouterHealth       string
	Router             string
	DefaultSbx         string
	Build              string
	ActiveTasks        int
	Queued             int
	TaskPollIntervalMS int
}
