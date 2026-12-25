// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Runtime owns the mutable state for the TUI. Callers read immutable
// Snapshots via Subscribe / Snapshot and drive operator actions via the
// typed methods (Abort, ProvisionSandbox, …). All state transitions happen on
// the Runtime's own goroutine or under its mutex; callers never mutate state.
type Runtime struct {
	mu               sync.RWMutex
	snap             Snapshot
	backend          lifecycleBackend
	runDone          <-chan struct{}
	running          bool
	subs             []chan Snapshot
	logSubs          []chan LogLine
	bridgeCh         map[string]chan BridgeEvent
	bridgeCx         map[string]context.CancelFunc
	sbOps            map[string]struct{}
	vmOps            map[string]struct{}
	pendingLinks     []pendingLink
	taskPollInterval time.Duration

	actions chan func() // external actions serialized onto the main loop
}

// Bounds for the task-status poll interval. Anything outside this range is
// clamped — sub-second polling hammers the sandbox exec layer and intervals
// over a minute make terminal detection feel laggy.
const (
	TaskPollIntervalDefault = time.Second
	TaskPollIntervalMin     = 250 * time.Millisecond
	TaskPollIntervalMax     = 30 * time.Second
)

const (
	pendingSandboxPrefix = "sbx-pending-"
	pendingVMPrefix      = "vm-pending-"
	pendingBYOVMPrefix   = "byovm-pending-"
)

type pendingLink struct {
	SandboxID string
	VMID      string
	Role      BindingRole
}

// RuntimeOptions configures the minimal runtime. Binary/BaseArgs enable the
// built-in CLI runner; tests in this package can inject the private backend.
type RuntimeOptions struct {
	Binary   string
	BaseArgs []string
	backend  lifecycleBackend
}

// NewRuntime returns a runtime shell by default, or a CLI-backed runtime when
// Binary/BaseArgs are supplied.
func NewRuntime(opts ...RuntimeOptions) *Runtime {
	if len(opts) == 0 {
		return NewEmptyRuntime()
	}
	opt := opts[0]
	backend := opt.backend
	if backend == nil && strings.TrimSpace(opt.Binary) != "" {
		backend = NewCLIBackend(opt.Binary, opt.BaseArgs)
	}
	now := time.Now().UTC()
	return newRuntime(emptySnapshot(now), backend, now)
}

// NewEmptyRuntime returns a runtime shell without live records.
func NewEmptyRuntime() *Runtime {
	now := time.Now().UTC()
	return newRuntime(emptySnapshot(now), nil, now)
}

func emptySnapshot(now time.Time) Snapshot {
	return Snapshot{
		Now:        now,
		AuthStatus: "unknown",
		Router:     "loading",
	}
}

func newRuntime(initial Snapshot, backend lifecycleBackend, now time.Time) *Runtime {
	initial.TaskPollIntervalMS = int(TaskPollIntervalDefault / time.Millisecond)
	return &Runtime{
		snap:             initial,
		backend:          backend,
		bridgeCh:         make(map[string]chan BridgeEvent),
		bridgeCx:         make(map[string]context.CancelFunc),
		sbOps:            make(map[string]struct{}),
		vmOps:            make(map[string]struct{}),
		pendingLinks:     []pendingLink{},
		taskPollInterval: TaskPollIntervalDefault,
		actions:          make(chan func(), 32),
	}
}

// TaskPollInterval returns the current cadence used to poll `task status`
// while a bridge session is following a live harness task.
func (s *Runtime) TaskPollInterval() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.taskPollInterval <= 0 {
		return TaskPollIntervalDefault
	}
	return s.taskPollInterval
}

// SetTaskPollInterval updates the cadence used to poll `task status`. The
// value is clamped to [TaskPollIntervalMin, TaskPollIntervalMax].
func (s *Runtime) SetTaskPollInterval(d time.Duration) {
	if d < TaskPollIntervalMin {
		d = TaskPollIntervalMin
	}
	if d > TaskPollIntervalMax {
		d = TaskPollIntervalMax
	}
	s.mu.Lock()
	s.taskPollInterval = d
	s.snap.TaskPollIntervalMS = int(d / time.Millisecond)
	s.mu.Unlock()
}

// Run blocks and drives the runtime until ctx is done.
func (s *Runtime) Run(ctx context.Context) {
	s.mu.Lock()
	s.runDone = ctx.Done()
	s.running = true
	s.mu.Unlock()

	if s.backend != nil {
		go s.refreshLoop(ctx)
	}

	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for _, cancel := range s.bridgeCx {
				cancel()
			}
			s.runDone = nil
			s.running = false
			s.mu.Unlock()
			return
		case now := <-tick.C:
			s.advance(now)
			s.publish()
		case a := <-s.actions:
			s.mu.Lock()
			a()
			s.mu.Unlock()
			s.publish()
		}
	}
}

func (s *Runtime) refreshLoop(ctx context.Context) {
	s.refreshOnce(ctx)

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refreshOnce(ctx)
		}
	}
}

func (s *Runtime) refreshOnce(ctx context.Context) {
	live, err := s.backend.Refresh(ctx)
	if err != nil {
		s.appendLogAsync(LogWarn, SourceCLI, "refresh lifecycle registries: "+err.Error(), nil)
		return
	}

	s.enqueueCritical(func() {
		s.applyLifecycleSnapshot(live)
	})
}

func (s *Runtime) applyLifecycleSnapshot(live LifecycleSnapshot) {
	s.mergeLifecycleSandboxes(live.Sandboxes)
	s.mergeLifecycleVMs(live.BYOVMs)
	s.snap.Bindings = append([]Binding{}, live.Bindings...)
	s.expandSingleLinkBindingsLocked()
	s.snap.Providers = append([]Provider{}, live.Providers...)
	s.snap.Routes = append([]Route{}, live.Routes...)
	s.applyInferenceTelemetrySnapshot(live)
	s.snap.Config = append([]ConfigNode{}, live.Config...)
	s.applyLifecycleStatus(live)
	s.snap.RouterHealth = live.RouterHealth
	s.reconcileActiveTasksLocked(live.ActiveTasks)
}

func (s *Runtime) mergeLifecycleSandboxes(sandboxes []Sandbox) {
	pendingSandboxes := make([]Sandbox, 0, len(s.snap.Sandboxes))
	liveSandboxes := normalizeLiveSandboxes(sandboxes)
	liveSandboxIDs := make(map[string]struct{}, len(liveSandboxes))
	for _, sb := range liveSandboxes {
		liveSandboxIDs[sb.ID] = struct{}{}
	}
	for _, sb := range s.snap.Sandboxes {
		if _, ok := liveSandboxIDs[sb.ID]; ok {
			continue
		}
		if replacementID, ok := s.replacementSandboxIDForPending(sb, liveSandboxes); ok {
			delete(s.sbOps, sb.ID)
			s.remapSandboxLogsLocked(sb.ID, replacementID)
			s.resolvePendingSandboxLinkLocked(sb.ID, replacementID)
			if s.snap.DefaultSbx == sb.ID {
				s.snap.DefaultSbx = replacementID
			}
			continue
		}
		if s.keepLocalSandbox(sb) {
			pendingSandboxes = append(pendingSandboxes, sb)
		}
	}
	s.snap.Sandboxes = append(liveSandboxes, pendingSandboxes...)
	s.normalizeDefaultSandboxLocked()
}

func (s *Runtime) mergeLifecycleVMs(liveVMs []BYOVM) {
	pendingVMs := make([]BYOVM, 0, len(s.snap.BYOVMs))
	liveVMIDs := make(map[string]struct{}, len(liveVMs))
	for _, vm := range liveVMs {
		liveVMIDs[vm.ID] = struct{}{}
	}
	for _, vm := range s.snap.BYOVMs {
		if _, ok := liveVMIDs[vm.ID]; ok {
			continue
		}
		if s.keepLocalVM(vm) {
			pendingVMs = append(pendingVMs, vm)
		}
	}
	s.snap.BYOVMs = append(append([]BYOVM{}, liveVMs...), pendingVMs...)
}

func (s *Runtime) applyLifecycleStatus(live LifecycleSnapshot) {
	if live.Router != "" {
		s.snap.Router = live.Router
	}
	if live.Gateway != "" {
		s.snap.Gateway = live.Gateway
	}
	if live.AuthStatus != "" {
		s.snap.AuthStatus = live.AuthStatus
	}
	if live.Build != "" {
		s.snap.Build = live.Build
	}
}

func (s *Runtime) applyInferenceTelemetrySnapshot(live LifecycleSnapshot) {
	if len(live.Metrics) > 0 {
		s.snap.Metrics = append([]InferenceMetric{}, live.Metrics...)
	} else {
		s.snap.Metrics = pruneInferenceMetrics(s.snap.Metrics, time.Now().UTC())
	}
	if len(live.RouteMetrics) > 0 {
		s.snap.RouteMetrics = copyInferenceMetricMap(live.RouteMetrics)
	} else {
		s.snap.RouteMetrics = pruneInferenceMetricMap(s.snap.RouteMetrics, time.Now().UTC())
	}
	if len(live.Recent) > 0 {
		s.snap.Recent = append([]RecentRequest{}, live.Recent...)
	} else {
		s.snap.Recent = pruneRecentInferenceRequests(s.snap.Recent, time.Now().UTC())
	}
}

func copyInferenceMetricMap(src map[string][]InferenceMetric) map[string][]InferenceMetric {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string][]InferenceMetric, len(src))
	for key, values := range src {
		dst[key] = append([]InferenceMetric{}, values...)
	}
	return dst
}

const localInferenceTelemetryTTL = 2 * time.Minute

func appendRecentInferenceRequest(requests []RecentRequest, req RecentRequest) []RecentRequest {
	requests = append(requests, req)
	if len(requests) > 200 {
		requests = requests[len(requests)-200:]
	}
	return pruneRecentInferenceRequests(requests, req.Time)
}

func appendInferenceMetricSample(samples []InferenceMetric, sample InferenceMetric) []InferenceMetric {
	if len(samples) > 0 && samples[len(samples)-1].Time.Equal(sample.Time) {
		last := &samples[len(samples)-1]
		last.ReqS += sample.ReqS
		if sample.P50 > last.P50 {
			last.P50 = sample.P50
		}
		if sample.Err > last.Err {
			last.Err = sample.Err
		}
		return pruneInferenceMetrics(samples, sample.Time)
	}
	samples = append(samples, sample)
	return pruneInferenceMetrics(samples, sample.Time)
}

func pruneRecentInferenceRequests(requests []RecentRequest, now time.Time) []RecentRequest {
	if len(requests) == 0 {
		return nil
	}
	cutoff := now.Add(-localInferenceTelemetryTTL)
	out := requests[:0]
	for _, req := range requests {
		if req.Time.IsZero() || !req.Time.Before(cutoff) {
			out = append(out, req)
		}
	}
	return out
}

func pruneInferenceMetricMap(metrics map[string][]InferenceMetric, now time.Time) map[string][]InferenceMetric {
	if len(metrics) == 0 {
		return nil
	}
	out := make(map[string][]InferenceMetric, len(metrics))
	for alias, samples := range metrics {
		if pruned := pruneInferenceMetrics(samples, now); len(pruned) > 0 {
			out[alias] = pruned
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func pruneInferenceMetrics(samples []InferenceMetric, now time.Time) []InferenceMetric {
	if len(samples) == 0 {
		return nil
	}
	cutoff := now.Add(-localInferenceTelemetryTTL)
	out := samples[:0]
	for _, sample := range samples {
		if sample.Time.IsZero() || !sample.Time.Before(cutoff) {
			out = append(out, sample)
		}
	}
	return out
}

func (s *Runtime) keepLocalSandbox(sb Sandbox) bool {
	if _, ok := s.sbOps[sb.ID]; ok {
		return true
	}
	if sb.State == SandboxFailed && strings.TrimSpace(sb.LastError) != "" {
		return true
	}
	return isRecentLifecycleUpdate(sb.StateEntered)
}

func (s *Runtime) replacementSandboxIDForPending(pending Sandbox, liveSandboxes []Sandbox) (string, bool) {
	if !strings.HasPrefix(pending.ID, pendingSandboxPrefix) {
		return "", false
	}
	if _, ok := s.sbOps[pending.ID]; !ok {
		return "", false
	}
	for _, live := range liveSandboxes {
		if live.ID == "" || live.ID == pending.ID {
			continue
		}
		if replacesPendingSandbox(pending, live) {
			return live.ID, true
		}
	}
	return "", false
}

func replacesPendingSandbox(pending, live Sandbox) bool {
	pendingName := strings.TrimSpace(pending.Name)
	liveName := strings.TrimSpace(live.Name)
	namesMatch := pendingName != "" && pendingName != pending.ID && liveName == pendingName
	if sandboxCreatedNearPending(pending, live) {
		return true
	}
	return namesMatch && (pending.CreatedAt.IsZero() || live.CreatedAt.IsZero())
}

func sandboxCreatedNearPending(pending, live Sandbox) bool {
	if pending.CreatedAt.IsZero() || live.CreatedAt.IsZero() {
		return false
	}
	earliest := pending.CreatedAt.Add(-2 * time.Second)
	latest := pending.CreatedAt.Add(2 * time.Minute)
	return !live.CreatedAt.Before(earliest) && !live.CreatedAt.After(latest)
}

func (s *Runtime) keepLocalVM(vm BYOVM) bool {
	if _, ok := s.vmOps[vm.ID]; ok {
		return true
	}
	if vm.Agent == AgentFailed && strings.TrimSpace(vm.LastError) != "" {
		return true
	}
	return isRecentLifecycleUpdate(vm.StateEntered)
}

func (s *Runtime) normalizeDefaultSandboxLocked() {
	if len(s.snap.Sandboxes) == 0 {
		s.snap.DefaultSbx = ""
		return
	}
	for _, sb := range s.snap.Sandboxes {
		if sb.ID == s.snap.DefaultSbx {
			return
		}
	}
	s.snap.DefaultSbx = s.snap.Sandboxes[0].ID
}

func normalizeLiveSandboxes(sandboxes []Sandbox) []Sandbox {
	out := append([]Sandbox{}, sandboxes...)
	now := time.Now().UTC()
	for i := range out {
		if out[i].StateEntered.IsZero() {
			if !out[i].CreatedAt.IsZero() {
				out[i].StateEntered = out[i].CreatedAt
			} else {
				out[i].StateEntered = now
			}
		}
		if out[i].CreatedAt.IsZero() {
			out[i].CreatedAt = out[i].StateEntered
		}
	}
	return out
}

func isRecentLifecycleUpdate(t time.Time) bool {
	return !t.IsZero() && time.Since(t) < 15*time.Second
}

// HasBackend reports whether the runtime can invoke live CLI operations.
func (s *Runtime) HasBackend() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backend != nil
}

// Snapshot returns the current immutable Snapshot. Safe for concurrent use.
func (s *Runtime) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneSnapshot(s.snap)
}

// Subscribe returns a buffered channel that receives a Snapshot on every tick.
// The runtime drops slow subscribers by using a non-blocking send.
func (s *Runtime) Subscribe() <-chan Snapshot {
	ch := make(chan Snapshot, 4)
	s.mu.Lock()
	s.subs = append(s.subs, ch)
	s.mu.Unlock()
	return ch
}

// Logs returns a buffered channel that receives every new log line.
func (s *Runtime) Logs() <-chan LogLine {
	ch := make(chan LogLine, 32)
	s.mu.Lock()
	s.logSubs = append(s.logSubs, ch)
	s.mu.Unlock()
	return ch
}

// BridgeEvents returns the channel of NDJSON events for a given run. If the
// task is not yet running, returns nil. Closes when the task terminates.
func (s *Runtime) BridgeEvents(runID string) <-chan BridgeEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bridgeCh[runID]
}

func (s *Runtime) lifecycleContext() context.Context {
	s.mu.RLock()
	done := s.runDone
	s.mu.RUnlock()
	return contextForLifecycleDone(done)
}

// lifecycleContextLocked is lifecycleContext for callers that already hold
// s.mu (e.g. applyLifecycleSnapshot, which runs under the action lock).
// Re-acquiring the lock there would deadlock.
func (s *Runtime) lifecycleContextLocked() context.Context {
	return contextForLifecycleDone(s.runDone)
}

type lifecycleDoneContext struct {
	done <-chan struct{}
}

func contextForLifecycleDone(done <-chan struct{}) context.Context {
	if done == nil {
		return context.Background()
	}
	return lifecycleDoneContext{done: done}
}

func (c lifecycleDoneContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c lifecycleDoneContext) Done() <-chan struct{}       { return c.done }
func (c lifecycleDoneContext) Value(any) any               { return nil }
func (c lifecycleDoneContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func (s *Runtime) appendLogAsync(level LogLevel, source LogSource, msg string, fields map[string]string) {
	s.enqueue(func() {
		s.appendLogLocked(LogLine{
			Time:   time.Now().UTC(),
			Level:  level,
			Source: source,
			Msg:    strings.TrimSpace(msg),
			Fields: fields,
		})
	})
}

func (s *Runtime) backendUnavailable(source LogSource, action string) {
	s.appendLogAsync(LogError, source, action+" unavailable: live backend is not configured", nil)
}

func (s *Runtime) appendLogLocked(line LogLine) {
	if line.Time.IsZero() {
		line.Time = time.Now().UTC()
	}
	line.Msg = redactSensitiveText(line.Msg)
	if line.Fields == nil {
		line.Fields = map[string]string{}
	} else {
		line.Fields = redactSensitiveFields(line.Fields)
	}
	if strings.TrimSpace(line.Msg) == "" {
		return
	}
	s.snap.Logs = appendLog(s.snap.Logs, line)
	for _, sub := range s.logSubs {
		select {
		case sub <- line:
		default:
		}
	}
}

func (s *Runtime) enqueue(f func()) {
	select {
	case s.actions <- f:
	default:
	}
}

func (s *Runtime) enqueueCritical(f func()) {
	s.mu.RLock()
	done := s.runDone
	running := s.running
	s.mu.RUnlock()
	if !running {
		s.enqueue(f)
		return
	}
	select {
	case s.actions <- f:
	case <-done:
	}
}

// ---- Internal tick logic (called with s.mu held unless otherwise noted). ----

func (s *Runtime) publish() {
	s.mu.Lock()
	s.deriveBindings()
	snap := cloneSnapshot(s.snap)
	subs := append([]chan Snapshot{}, s.subs...)
	s.mu.Unlock()

	for _, sub := range subs {
		select {
		case sub <- snap:
		default:
		}
	}
}

// ---- helpers: sandbox and BYOVM lifecycle ----

// ---- ring helpers ----

func appendLog(ring []LogLine, l LogLine) []LogLine {
	ring = append(ring, l)
	if len(ring) > 10000 {
		ring = ring[len(ring)-10000:]
	}
	return ring
}

func cloneSnapshot(src Snapshot) Snapshot {
	dst := src
	dst.Sandboxes = cloneSandboxes(src.Sandboxes)
	dst.BYOVMs = cloneBYOVMs(src.BYOVMs)
	dst.Tasks = append([]Task(nil), src.Tasks...)
	dst.Providers = cloneProviders(src.Providers)
	dst.Routes = append([]Route(nil), src.Routes...)
	dst.Metrics = append([]InferenceMetric(nil), src.Metrics...)
	dst.RouteMetrics = copyInferenceMetricMap(src.RouteMetrics)
	dst.Recent = append([]RecentRequest(nil), src.Recent...)
	dst.Logs = cloneLogLines(src.Logs)
	dst.Credentials = append([]Credential(nil), src.Credentials...)
	dst.Config = cloneConfigNodes(src.Config)
	dst.Segments = append([]Segment(nil), src.Segments...)
	dst.Bindings = append([]Binding(nil), src.Bindings...)
	return dst
}

func cloneSandboxes(src []Sandbox) []Sandbox {
	if len(src) == 0 {
		return nil
	}
	dst := append([]Sandbox(nil), src...)
	for i := range dst {
		dst[i].BoundVMs = append([]Binding(nil), src[i].BoundVMs...)
	}
	return dst
}

func cloneBYOVMs(src []BYOVM) []BYOVM {
	if len(src) == 0 {
		return nil
	}
	dst := append([]BYOVM(nil), src...)
	for i := range dst {
		dst[i].Caps = append([]string(nil), src[i].Caps...)
		dst[i].BoundSandboxes = append([]Binding(nil), src[i].BoundSandboxes...)
	}
	return dst
}

func cloneProviders(src []Provider) []Provider {
	if len(src) == 0 {
		return nil
	}
	dst := append([]Provider(nil), src...)
	for i := range dst {
		dst[i].Models = append([]string(nil), src[i].Models...)
	}
	return dst
}

func cloneLogLines(src []LogLine) []LogLine {
	if len(src) == 0 {
		return nil
	}
	dst := append([]LogLine(nil), src...)
	for i := range dst {
		dst[i].Fields = copyLogFields(src[i].Fields)
	}
	return dst
}

func cloneConfigNodes(src []ConfigNode) []ConfigNode {
	if len(src) == 0 {
		return nil
	}
	dst := append([]ConfigNode(nil), src...)
	for i := range dst {
		dst[i].Children = cloneConfigNodes(src[i].Children)
	}
	return dst
}

func pickName(name, id string) string {
	if name == "" {
		return id
	}
	return name
}

func pickValue(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
