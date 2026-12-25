// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	taskCanceledEventKind = "task.canceled"
	taskFailedEventKind   = "task.failed"
)

// Abort cooperatively stops a running task. Fires `task stop` against the
// harness (best-effort) and emits task.canceled / exit 130 so the TUI gets
// immediate feedback even if the harness call is slow.
//
// `forceTerminate` is invoked directly rather than via `enqueue`: the action
// loop holds s.mu while executing enqueued callbacks, and forceTerminate
// re-acquires s.mu via emitTaskEvent — running it under the action loop
// would deadlock.
func (s *Runtime) Abort(runID string) {
	sbx, live := s.liveTaskSandboxID(runID)
	if !live {
		return
	}
	if sbx != "" {
		s.runTaskTerminationOp(taskStopOperation(sbx, runID))
	}
	s.forceTerminate(runID, taskCanceledEventKind, 130, "operator abort")
}

// Kill force-terminates a task — issues `task stop` followed by
// `task destroy` against the harness (both best-effort) and emits
// task.failed / exit 1 immediately so operator intent is reflected in the
// TUI without waiting for the harness round-trip.
func (s *Runtime) Kill(runID string) {
	sbx, live := s.liveTaskSandboxID(runID)
	if !live {
		return
	}
	if sbx != "" {
		s.runTaskTerminationOp(taskStopOperation(sbx, runID))
		s.runTaskTerminationOp(taskDestroyOperation(sbx, runID))
	}
	s.forceTerminate(runID, taskFailedEventKind, 1, "operator kill (SIGKILL after 5s grace)")
}

// Timeout marks a running task as timed out; terminal event is task.timeout / exit 124.
func (s *Runtime) Timeout(runID string) {
	sbx, live := s.liveTaskSandboxID(runID)
	if !live {
		return
	}
	if sbx != "" {
		s.runTaskTerminationOp(taskStopOperation(sbx, runID))
	}
	s.forceTerminate(runID, "task.timeout", 124, "--timeout elapsed")
}

// runTaskTerminationOp fires an Operation against the backend in a detached
// goroutine. The TUI has already emitted a terminal bridge event for the
// task by the time this is called, so we don't block on the CLI roundtrip
// and we don't surface a fresh error if it fails — the operator's intent
// is already reflected; the worst case is the harness keeps running until
// it notices the task was stopped or until the sandbox is destroyed.
func (s *Runtime) runTaskTerminationOp(op Operation) {
	if s.backend == nil {
		return
	}
	op = normalizeOperation(op)
	ctx := s.lifecycleContext()
	go func() {
		if _, err := s.backend.RunOperation(ctx, op, nil); err != nil {
			s.appendLogAsync(LogWarn, op.Source,
				op.ID+" best-effort cleanup failed: "+summarizeLifecycleError(err),
				copyLogFields(op.Fields))
		}
	}()
}

func (s *Runtime) liveTaskSandboxID(runID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.bridgeCh[runID]; !ok {
		return "", false
	}
	for _, task := range s.snap.Tasks {
		if task.RunID == runID {
			return task.SandboxID, true
		}
	}
	return "", true
}

// StartTask creates a live task row and starts the backend runner.
func (s *Runtime) StartTask(req TaskRunRequest) string {
	req = normalizeTaskRunRequest(req)
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "run_" + hex4()
		req.RunID = runID
	}

	if s.backend == nil {
		s.backendUnavailable(SourceBridge, "task run")
		return ""
	}

	ctx, cancel := context.WithCancel(s.lifecycleContext())
	ch := make(chan BridgeEvent, 128)
	now := time.Now().UTC()

	s.mu.Lock()
	s.bridgeCh[runID] = ch
	s.bridgeCx[runID] = cancel
	task := Task{
		RunID:     runID,
		SandboxID: req.SandboxID,
		Status:    TaskRunning,
		Phase:     "init",
		CreatedAt: now,
		StartedAt: &now,
	}
	s.snap.Tasks = append([]Task{task}, s.snap.Tasks...)
	s.trimTaskHistoryLocked()
	s.appendLogLocked(LogLine{
		Time: now, Level: LogInfo, Source: SourceBridge, RunID: runID,
		Msg:    "task requested from TUI",
		Fields: map[string]string{"sbx": req.SandboxID, "task_id": runID},
	})
	s.mu.Unlock()

	go s.runTaskLive(ctx, runID, req)
	return runID
}

// reconcileActiveTasksLocked re-attaches the runtime to harness tasks that are
// running on a target but are not yet tracked in this TUI session. The harness
// runs detached, so a task can outlive the TUI process; without this, a running
// task is invisible after a restart (and silently blocks new starts on that
// target). Runs under s.mu (called from applyLifecycleSnapshot).
func (s *Runtime) reconcileActiveTasksLocked(active []ActiveTaskInfo) {
	for _, info := range active {
		runID := strings.TrimSpace(info.TaskID)
		sandboxID := strings.TrimSpace(info.SandboxID)
		if runID == "" || sandboxID == "" {
			continue
		}
		if _, tracked := s.bridgeCh[runID]; tracked {
			continue // already live/adopted this session
		}
		if s.taskRowExistsLocked(runID) {
			continue // already have a row (e.g. ended) — don't resurrect it
		}
		s.adoptRunningTaskLocked(sandboxID, runID, info.State)
	}
}

func (s *Runtime) taskRowExistsLocked(runID string) bool {
	for i := range s.snap.Tasks {
		if s.snap.Tasks[i].RunID == runID {
			return true
		}
	}
	return false
}

// adoptRunningTaskLocked materializes a live task row + bridge channel for a
// task already running on the harness and starts a poller that tracks it to
// terminal. The adopted task is indistinguishable from one started this session
// (Abort/Kill work, progress streams). Runs under s.mu.
func (s *Runtime) adoptRunningTaskLocked(sandboxID, runID, harnessState string) {
	if s.backend == nil {
		return
	}
	now := time.Now().UTC()
	ctx, cancel := context.WithCancel(s.lifecycleContextLocked())
	ch := make(chan BridgeEvent, 128)
	s.bridgeCh[runID] = ch
	s.bridgeCx[runID] = cancel
	task := Task{
		RunID:     runID,
		SandboxID: sandboxID,
		Status:    taskStatusForHarnessState(harnessState),
		Phase:     harnessStatePhase(harnessState),
		CreatedAt: now,
		StartedAt: &now,
	}
	s.snap.Tasks = append([]Task{task}, s.snap.Tasks...)
	s.trimTaskHistoryLocked()
	s.appendLogLocked(LogLine{
		Time: now, Level: LogInfo, Source: SourceBridge, RunID: runID,
		Msg:    "re-attached to running task discovered on harness",
		Fields: map[string]string{"sbx": sandboxID, "task_id": runID, "state": harnessState},
	})
	go s.trackAdoptedTask(ctx, runID, sandboxID, now)
}

// trackAdoptedTask polls a re-attached task until the harness reports a terminal
// state, then closes the bridge — mirroring the tail of runTaskLive without
// re-issuing `task start` (the task is already running).
func (s *Runtime) trackAdoptedTask(ctx context.Context, runID, sandboxID string, started time.Time) {
	defer s.finishLiveTask(runID)
	s.pollTaskUntilTerminal(ctx, runID, sandboxID, started)
}

// taskStatusForHarnessState maps a harness state onto the initial TUI status for
// an adopted task row.
func taskStatusForHarnessState(state string) TaskStatus {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "awaiting_feedback", "paused":
		return TaskExecuting
	default:
		return TaskRunning
	}
}

func (s *Runtime) runTaskLive(ctx context.Context, runID string, req TaskRunRequest) {
	defer s.finishLiveTask(runID)

	started := time.Now().UTC()
	s.emitTaskEvent(runID, BridgeEvent{
		Phase: "init",
		Kind:  "task.started",
		Payload: map[string]any{
			"sandbox": req.SandboxID,
			"task_id": runID,
		},
	})

	startOp := taskStartOperation(req)
	if _, err := s.backend.RunOperation(ctx, startOp, func(msg string) {
		s.emitTaskEvent(runID, BridgeEvent{
			Phase:   "executing",
			Kind:    "task.progress",
			Payload: map[string]any{"message": msg},
		})
	}); err != nil {
		s.emitTaskStartFailure(runID, err, started)
		return
	}

	// `task start` is fire-and-forget on the CLI side: it launches the
	// harness in the background and returns once the task is *runnable*,
	// not when it completes. Poll `task status` until the harness reports
	// a real terminal state so the TUI mirrors actual progress.
	s.pollTaskUntilTerminal(ctx, runID, req.SandboxID, started)
}

func (s *Runtime) pollTaskUntilTerminal(ctx context.Context, runID, sandboxID string, started time.Time) {
	lastState := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.TaskPollInterval()):
		}

		if s.taskHasEnded(runID) {
			return
		}

		statusOp := taskStatusOperation(sandboxID, runID)
		result, err := s.backend.RunOperation(ctx, statusOp, nil)
		if err != nil {
			s.handleTaskStatusError(ctx, runID, err, started)
			return
		}

		status := parseHarnessStatus(result.Output)
		if s.emitHarnessTerminalEvent(runID, status, started) {
			return
		}

		if status.State != "" && status.State != lastState {
			s.emitTaskEvent(runID, BridgeEvent{
				Phase:   harnessStatePhase(status.State),
				Kind:    "task.progress",
				Payload: map[string]any{"state": status.State},
			})
			lastState = status.State
		}
	}
}

func (s *Runtime) handleTaskStatusError(ctx context.Context, runID string, err error, started time.Time) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	// Treat persistent status errors as a failure rather than looping forever;
	// the harness may have crashed or the sandbox lost its bridge.
	s.emitTaskEvent(runID, BridgeEvent{
		Phase: "terminal", Kind: taskFailedEventKind,
		Payload:  map[string]any{"error": summarizeLifecycleError(err), "started_at": started.Format(time.RFC3339)},
		Terminal: true, ExitCode: 1,
	})
}

func (s *Runtime) emitHarnessTerminalEvent(runID string, status harnessStatus, started time.Time) bool {
	kind, code, terminal := harnessTerminalEvent(status.State, status.Reason)
	if !terminal {
		return false
	}
	payload := map[string]any{"state": status.State, "started_at": started.Format(time.RFC3339)}
	if status.Reason != "" {
		payload["reason"] = status.Reason
	}
	s.emitTaskEvent(runID, BridgeEvent{Phase: "terminal", Kind: kind, Payload: payload, Terminal: true, ExitCode: code})
	return true
}

func (s *Runtime) emitTaskStartFailure(runID string, err error, started time.Time) {
	if s.taskHasEnded(runID) {
		return
	}
	kind, code := taskFailedEventKind, 1
	if errors.Is(err, context.Canceled) {
		kind, code = taskCanceledEventKind, 130
	}
	s.emitTaskEvent(runID, BridgeEvent{
		Phase: "terminal",
		Kind:  kind,
		Payload: map[string]any{
			"error":      summarizeLifecycleError(err),
			"started_at": started.Format(time.RFC3339),
		},
		Terminal: true,
		ExitCode: code,
	})
}

type harnessStatus struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// parseHarnessStatus extracts the harness state/reason fields from a
// `task status --task-id <id>` JSON payload. Returns empty fields on parse
// error so the caller treats the tick as "still running, try again".
func parseHarnessStatus(raw []byte) harnessStatus {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return harnessStatus{}
	}
	var payload harnessStatus
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return harnessStatus{}
	}
	payload.State = strings.TrimSpace(payload.State)
	payload.Reason = strings.TrimSpace(payload.Reason)
	return payload
}

// harnessTerminalEvent maps a harness `state` value onto the bridge-level
// terminal event the TUI should emit. Returns (kind, exit, true) for
// terminal states and ("", 0, false) while the task is still active.
func harnessTerminalEvent(state, reason string) (string, int, bool) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed":
		return "task.completed", 0, true
	case "failed", "interrupted":
		return taskFailedEventKind, 1, true
	case "stopped", "canceled", "cancelled":
		return taskCanceledEventKind, 130, true
	case "paused":
		if strings.EqualFold(strings.TrimSpace(reason), "stopped") {
			return taskCanceledEventKind, 130, true
		}
		return "", 0, false
	default:
		return "", 0, false
	}
}

// harnessStatePhase maps a harness state onto a TUI phase label so the
// bridge session pane reflects the actual lifecycle rather than the
// initial "init" placeholder.
func harnessStatePhase(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "starting":
		return "preflight"
	case "running":
		return "executing"
	case "awaiting_feedback", "paused":
		return "executing"
	default:
		return "executing"
	}
}

func (s *Runtime) emitTaskEvent(runID string, evt BridgeEvent) {
	now := time.Now().UTC()
	s.mu.Lock()
	ch := s.bridgeCh[runID]
	if ch == nil {
		s.mu.Unlock()
		return
	}
	if evt.RunID == "" {
		evt.RunID = runID
	}
	if evt.EventID == "" {
		evt.EventID = "evt_" + hex4()
	}
	if evt.Timestamp.IsZero() {
		evt.Timestamp = now
	}
	if evt.Payload == nil {
		evt.Payload = map[string]any{}
	}

	if s.updateTaskForEventLocked(runID, evt, now) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	select {
	case ch <- evt:
	default:
	}
}

func (s *Runtime) updateTaskForEventLocked(runID string, evt BridgeEvent, now time.Time) bool {
	for i := range s.snap.Tasks {
		t := &s.snap.Tasks[i]
		if t.RunID != runID {
			continue
		}
		if t.EndedAt != nil {
			return true
		}
		t.EventCounter++
		if evt.Phase != "" {
			t.Phase = evt.Phase
		}
		if !evt.Terminal {
			t.Status = taskStatusForPhase(evt.Phase, t.Status)
			s.appendLogLocked(taskEventLogLine(evt, *t))
			return false
		}
		end := evt.Timestamp
		if end.IsZero() {
			end = now
		}
		t.EndedAt = &end
		if t.StartedAt != nil {
			t.DurationMS = int(end.Sub(*t.StartedAt).Milliseconds())
		}
		t.Phase = "terminal"
		t.ExitCode = evt.ExitCode
		t.Status = taskStatusForTerminal(evt.Kind, evt.ExitCode)
		msg := fmt.Sprintf("task finished status=%s exit=%d", t.Status, t.ExitCode)
		if detail := bridgeTerminalDetail(evt.Payload); detail != "" {
			msg += " " + detail
		}
		s.appendLogLocked(LogLine{
			Time: end, Level: taskLogLevel(t.Status), Source: SourceBridge, RunID: runID,
			Msg:    msg,
			Fields: map[string]string{"sbx": t.SandboxID, "task_id": runID},
		})
		return false
	}
	return false
}

func (s *Runtime) finishLiveTask(runID string) {
	s.mu.Lock()
	ch := s.bridgeCh[runID]
	delete(s.bridgeCh, runID)
	delete(s.bridgeCx, runID)
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *Runtime) taskHasEnded(runID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, task := range s.snap.Tasks {
		if task.RunID == runID {
			return task.EndedAt != nil
		}
	}
	return false
}

func normalizeTaskRunRequest(req TaskRunRequest) TaskRunRequest {
	req.SandboxID = strings.TrimSpace(req.SandboxID)
	req.Prompt = strings.TrimSpace(req.Prompt)
	return req
}

func taskStatusForPhase(phase string, fallback TaskStatus) TaskStatus {
	switch phase {
	case "planning":
		return TaskPlanning
	case "executing":
		return TaskExecuting
	case "terminal":
		return fallback
	default:
		if fallback == "" || fallback == TaskQueued {
			return TaskRunning
		}
		return fallback
	}
}

func taskStatusForTerminal(kind string, code int) TaskStatus {
	switch kind {
	case "task.completed":
		return TaskDone
	case "task.timeout":
		return TaskTimeout
	case taskCanceledEventKind:
		return TaskCanceled
	default:
		if code == 0 {
			return TaskDone
		}
		return TaskFailed
	}
}

func taskLogLevel(status TaskStatus) LogLevel {
	switch status {
	case TaskDone:
		return LogInfo
	case TaskTimeout, TaskCanceled:
		return LogWarn
	default:
		return LogError
	}
}

func taskEventLogLine(evt BridgeEvent, t Task) LogLine {
	return LogLine{
		Time:   evt.Timestamp,
		Level:  taskEventLogLevel(evt),
		Source: SourceBridge,
		RunID:  evt.RunID,
		Msg:    taskEventLogMessage(evt),
		Fields: taskEventLogFields(evt, t),
	}
}

func taskEventLogLevel(evt BridgeEvent) LogLevel {
	kind := strings.ToLower(evt.Kind)
	if strings.Contains(kind, "failed") || strings.Contains(kind, "error") || payloadString(evt.Payload, "error") != "" {
		return LogError
	}
	if strings.Contains(kind, "warn") || strings.Contains(kind, "timeout") || strings.Contains(kind, "canceled") {
		return LogWarn
	}
	return LogInfo
}

func taskEventLogMessage(evt BridgeEvent) string {
	detail := summarizeTaskEventPayload(evt.Payload)
	if detail == "" {
		return evt.Kind
	}
	if evt.Kind == "agent.output" {
		return detail
	}
	return evt.Kind + " " + detail
}

func taskEventLogFields(evt BridgeEvent, t Task) map[string]string {
	fields := map[string]string{"sbx": t.SandboxID, "task_id": t.RunID}
	if evt.Phase != "" {
		fields["phase"] = evt.Phase
	}
	return fields
}

func summarizeTaskEventPayload(payload map[string]any) string {
	if len(payload) == 0 {
		return ""
	}
	if line := payloadString(payload, "line"); line != "" {
		return line
	}
	priority := []string{
		"error", "result", "reason", "status", "state", "cmd", "tool",
		"route", "model", "sandbox", "vm", "role", "host", "ports",
	}
	seen := make(map[string]struct{}, len(payload))
	parts := make([]string, 0, len(payload))
	for _, key := range priority {
		if value, ok := payload[key]; ok {
			parts = append(parts, key+"="+payloadLogValue(value))
			seen[key] = struct{}{}
		}
	}
	keys := make([]string, 0, len(payload))
	for key := range payload {
		if key == "line" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts = append(parts, key+"="+payloadLogValue(payload[key]))
	}
	return truncateLifecycleText(strings.Join(parts, " "), 420)
}

func payloadString(payload map[string]any, key string) string {
	value, ok := payload[key]
	if !ok {
		return ""
	}
	return truncateLifecycleText(compactLifecycleText(fmt.Sprint(value)), 420)
}

func payloadLogValue(value any) string {
	switch v := value.(type) {
	case map[string]any:
		return "{" + summarizeTaskEventPayload(v) + "}"
	case []string:
		return strings.Join(v, ",")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, payloadLogValue(item))
		}
		return strings.Join(parts, ",")
	default:
		return truncateLifecycleText(compactLifecycleText(fmt.Sprint(value)), 180)
	}
}

func bridgeTerminalDetail(payload map[string]any) string {
	for _, key := range []string{"error", "result", "reason"} {
		value, ok := payload[key]
		if !ok {
			continue
		}
		text := strings.TrimSpace(fmt.Sprint(value))
		if text == "" {
			continue
		}
		return key + "=" + truncateLifecycleText(compactLifecycleText(text), 240)
	}
	return ""
}

func (s *Runtime) forceTerminate(runID, kind string, code int, reason string) {
	s.mu.RLock()
	_, ok := s.bridgeCh[runID]
	cancel := s.bridgeCx[runID]
	s.mu.RUnlock()
	if !ok {
		return
	}
	s.emitTaskEvent(runID, BridgeEvent{
		Phase:    "terminal",
		Kind:     kind,
		Payload:  map[string]any{"reason": reason},
		Terminal: true,
		ExitCode: code,
	})
	if cancel != nil {
		cancel()
	}
}

func (s *Runtime) trimTaskHistoryLocked() {
	if len(s.snap.Tasks) > 40 {
		s.snap.Tasks = s.snap.Tasks[:40]
	}
}
