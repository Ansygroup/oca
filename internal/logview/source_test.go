// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package logview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"context"

	"ansy/oca/internal/config"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandbox"
)

func TestCodexAuditEventSummariesKeepDetails(t *testing.T) {
	for _, tc := range []struct{ data, want string }{
		{`{"message":"message text"}`, "message text"},
		{`{"text":"plain text"}`, "plain text"},
		{`{"item":{"text":"agent answer"}}`, "agent answer"},
		{`{"item":{"command":"pwd","status":"completed","exit_code":0}}`, "completed: pwd (exit 0)"},
		{`{"item":{"tool":"screenshot","status":"completed"}}`, "screenshot: completed"},
		{`{"event":"service_request.completed","service":"terminal","method":"GET","path":"/status","status_code":200}`, "terminal GET /status -> 200"},
		{`{"event":"turn.completed"}`, "turn.completed"},
		{`{}`, "audit"},
	} {
		var event ExecutionEvent
		if err := json.Unmarshal([]byte(`{"type":"audit","data":`+tc.data+`}`), &event); err != nil {
			t.Fatal(err)
		}
		if event.Message != tc.want || event.Data == nil {
			t.Fatalf("event=%+v, want=%s", event, tc.want)
		}
	}
}

type fakeManagedRuntime struct {
	result      openshell.Result
	results     []openshell.Result
	err         error
	args        []string
	argsHistory [][]string
}

func (f *fakeManagedRuntime) Run(_ context.Context, args ...string) (openshell.Result, error) {
	f.args = append([]string(nil), args...)
	f.argsHistory = append(f.argsHistory, append([]string(nil), args...))
	if len(f.results) > 0 {
		result := f.results[0]
		f.results = f.results[1:]
		return result, f.err
	}
	return f.result, f.err
}

func TestSimulatedSandboxLogSourceLoadReadsContainerAndExecutionLogs(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "demo")

	mustWriteFile(t, filepath.Join(sandboxDir, "container.log"), "booting\nready\n")
	mustWriteFile(t, filepath.Join(sandboxDir, "executions", "workflow.ndjson"), strings.Join([]string{
		`{"type":"log","ts":"2026-04-07T12:00:00Z","level":"INFO","message":"workflow started","source":"workflow","agent":"default","raw_type":"workflow_start","workflow_context":{"job":"demo","attempt":1}}`,
		`{"type":"log","ts":"2026-04-07T12:00:01Z","level":"INFO","message":"tool ran","source":"terminal_use","agent":"terminal_use","raw_type":"tool_output"}`,
	}, "\n"))

	source := NewSimulatedSandboxLogSource(root, "demo")

	data, err := source.Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if data.Target != "demo" {
		t.Fatalf("Target = %q, want %q", data.Target, "demo")
	}

	if len(data.ContainerLines) != 2 {
		t.Fatalf("len(ContainerLines) = %d, want 2", len(data.ContainerLines))
	}

	if got := data.ContainerLines[1]; got != "ready" {
		t.Fatalf("ContainerLines[1] = %q, want %q", got, "ready")
	}

	if len(data.Executions) != 1 {
		t.Fatalf("len(Executions) = %d, want 1", len(data.Executions))
	}

	if got := data.Executions[0].ID; got != "workflow" {
		t.Fatalf("Executions[0].ID = %q, want %q", got, "workflow")
	}

	if got := data.Executions[0].EventCount; got != 2 {
		t.Fatalf("Executions[0].EventCount = %d, want 2", got)
	}

	event := data.AllExecutionEvents()[0]
	if got := event.Timestamp; got != "2026-04-07T12:00:00Z" {
		t.Fatalf("AllExecutionEvents()[0].Timestamp = %q, want %q", got, "2026-04-07T12:00:00Z")
	}

	if got := event.Source; got != "workflow" {
		t.Fatalf("AllExecutionEvents()[0].Source = %q, want %q", got, "workflow")
	}

	if got := event.Agent; got != "default" {
		t.Fatalf("AllExecutionEvents()[0].Agent = %q, want %q", got, "default")
	}

	if got := event.RawType; got != "workflow_start" {
		t.Fatalf("AllExecutionEvents()[0].RawType = %q, want %q", got, "workflow_start")
	}

	if got := event.Message; got != "workflow started" {
		t.Fatalf("AllExecutionEvents()[0].Message = %q, want %q", got, "workflow started")
	}

	if got := event.WorkflowContext["job"]; got != "demo" {
		t.Fatalf("AllExecutionEvents()[0].WorkflowContext[\"job\"] = %v, want %q", got, "demo")
	}

	if got := event.WorkflowContext["attempt"]; got != float64(1) {
		t.Fatalf("AllExecutionEvents()[0].WorkflowContext[\"attempt\"] = %v, want %v", got, float64(1))
	}
}

func TestManagedSandboxLogSourceLoadsHarnessLog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := sandbox.NewStore(config.SandboxesPath())
	if err := store.UpsertSandbox(sandbox.Record{ID: "demo", Mode: "managed", AgentRuntime: "codex", ActiveTaskID: "task-1"}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeManagedRuntime{
		results: []openshell.Result{
			{Stdout: `{"ok":true,"data":{"events":[{"seq":1,"kind":"audit","data":{"message":"line one"}},{"seq":2,"kind":"audit","data":{"message":"line two"}}]}}`},
			{Stdout: `{"ok":true,"data":{"tasks":[]}}`},
		},
	}

	data, err := NewManagedSandboxLogSource("demo", runtime).Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if len(data.ContainerLines) != 2 {
		t.Fatalf("len(ContainerLines) = %d, want 2", len(data.ContainerLines))
	}
	if !strings.Contains(data.ContainerLines[1], "line two") {
		t.Fatalf("ContainerLines[1] = %q", data.ContainerLines[1])
	}
	if got := strings.Join(runtime.argsHistory[0], " "); !strings.Contains(got, "events --task-id task-1") {
		t.Fatalf("args = %q", got)
	}
}

func TestManagedSandboxLogSourceLoadsExecutionsFromHarnessTasks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := sandbox.NewStore(config.SandboxesPath())
	if err := store.UpsertSandbox(sandbox.Record{
		ID:                "demo",
		AgentRuntime:      "codex",
		Mode:              "managed",
		ActiveTaskRunsDir: "/runs",
	}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeManagedRuntime{
		results: []openshell.Result{
			{Stdout: `{"ok":true,"data":{"tasks":[{"task_id":"task-old","status":"succeeded"},{"task_id":"task-new","status":"running"}]}}`},
			{Stdout: `{"ok":true,"data":{"events":[{"seq":1,"kind":"audit","data":{"event":"task_started","timestamp":"2026-04-07T12:00:00Z","level":"INFO","message":"old started","source":"workflow","agent":"default"}},{"seq":2,"kind":"audit","data":{"event":"task_completed","timestamp":"2026-04-07T12:00:05Z","level":"INFO","message":"old completed","source":"workflow","agent":"default"}}]}}`},
			{Stdout: `{"ok":true,"data":{"events":[{"seq":1,"kind":"audit","data":{"event":"task_started","timestamp":"2026-04-07T12:10:00Z","level":"INFO","message":"new started","source":"workflow","agent":"default"}}]}}`},
		},
	}

	data, err := NewManagedSandboxLogSource("demo", runtime).Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if len(data.Executions) != 2 {
		t.Fatalf("len(Executions) = %d, want 2", len(data.Executions))
	}
	if data.Executions[0].ID != "task-new" {
		t.Fatalf("Executions[0].ID = %q, want %q", data.Executions[0].ID, "task-new")
	}
	if data.Executions[0].Status != "running" {
		t.Fatalf("Executions[0].Status = %q, want %q", data.Executions[0].Status, "running")
	}
	if data.Executions[1].ID != "task-old" {
		t.Fatalf("Executions[1].ID = %q, want %q", data.Executions[1].ID, "task-old")
	}
	if data.Executions[1].Status != "completed" {
		t.Fatalf("Executions[1].Status = %q, want %q", data.Executions[1].Status, "completed")
	}
	if got := len(data.AllExecutionEvents()); got != 3 {
		t.Fatalf("len(AllExecutionEvents()) = %d, want 3", got)
	}
	if got := strings.Join(runtime.argsHistory[0], " "); !strings.Contains(got, "run_with_harness.py") || !strings.Contains(got, " list") {
		t.Fatalf("list args = %q", got)
	}
	if got := strings.Join(runtime.argsHistory[1], " "); !strings.Contains(got, " events ") || !strings.Contains(got, "--task-id task-old") {
		t.Fatalf("events args = %q", got)
	}
}

func TestDecodeManagedExecutionEventsNormalizesHarnessDataEvents(t *testing.T) {
	raw := []byte(`{"events":[{"data":{"status":"in_progress","step_id":"step_0","step_text":"Open a new browser session and navigate to https://www.google.com"},"timestamp":"2026-05-14T15:25:54Z","type":"step_update"}],"task_id":"test-task-1"}`)

	events, err := decodeManagedExecutionEvents(raw)
	if err != nil {
		t.Fatalf("decodeManagedExecutionEvents() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(events))
	}

	event := events[0]
	if event.Timestamp != "2026-05-14T15:25:54Z" {
		t.Fatalf("Timestamp = %q, want %q", event.Timestamp, "2026-05-14T15:25:54Z")
	}
	if event.Message != "in_progress step_0: Open a new browser session and navigate to https://www.google.com" {
		t.Fatalf("Message = %q", event.Message)
	}

	row := FormatExecutionEventRow(event)
	for _, want := range []string{"2026-05-14T15:25:54Z", "step_update", "in_progress step_0", "Open a new browser session"} {
		if !strings.Contains(row, want) {
			t.Fatalf("FormatExecutionEventRow() = %q, want it to contain %q", row, want)
		}
	}

	details := strings.Join(FormatExecutionEventDetails("test-task-1", event), "\n")
	for _, want := range []string{"Data:", "status: in_progress", "step_id: step_0", "step_text: Open a new browser session"} {
		if !strings.Contains(details, want) {
			t.Fatalf("FormatExecutionEventDetails() = %q, want it to contain %q", details, want)
		}
	}
}

func TestDecodeManagedExecutionEventsAddsEnvelopeTaskIDToWorkflowContext(t *testing.T) {
	raw := []byte(`{"task_id":"task-from-envelope","events":[{"type":"step_update","timestamp":"2026-05-14T15:25:54Z","data":{"status":"running"}},{"type":"step_update","timestamp":"2026-05-14T15:25:55Z","workflow_context":{"task_id":"task-from-event","job":"demo"}}]}`)

	events, err := decodeManagedExecutionEvents(raw)
	if err != nil {
		t.Fatalf("decodeManagedExecutionEvents() error = %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("len(events) = %d, want 2", len(events))
	}
	if got := events[0].WorkflowContext["task_id"]; got != "task-from-envelope" {
		t.Fatalf("events[0].WorkflowContext[\"task_id\"] = %v, want %q", got, "task-from-envelope")
	}
	if got := events[1].WorkflowContext["task_id"]; got != "task-from-event" {
		t.Fatalf("events[1].WorkflowContext[\"task_id\"] = %v, want existing %q", got, "task-from-event")
	}
	if got := events[1].WorkflowContext["job"]; got != "demo" {
		t.Fatalf("events[1].WorkflowContext[\"job\"] = %v, want %q", got, "demo")
	}
}

func TestDecodeManagedExecutionEventsIgnoresNonStringEnvelopeTaskID(t *testing.T) {
	raw := []byte(`{"task_id":123,"events":[{"type":"step_update","timestamp":"2026-05-14T15:25:54Z"}]}`)

	events, err := decodeManagedExecutionEvents(raw)
	if err != nil {
		t.Fatalf("decodeManagedExecutionEvents() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(events))
	}
	if _, ok := events[0].WorkflowContext["task_id"]; ok {
		t.Fatalf("events[0].WorkflowContext has task_id for non-string envelope task_id: %#v", events[0].WorkflowContext)
	}
}

func TestManagedSandboxLogSourceUsesHarnessTaskStateForStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := sandbox.NewStore(config.SandboxesPath())
	if err := store.UpsertSandbox(sandbox.Record{
		ID:                "demo",
		AgentRuntime:      "codex",
		Mode:              "managed",
		ActiveTaskRunsDir: "/runs",
	}); err != nil {
		t.Fatalf("UpsertSandbox() error = %v", err)
	}

	runtime := &fakeManagedRuntime{
		results: []openshell.Result{
			{Stdout: `{"ok":true,"data":{"tasks":[{"task_id":"task-completed","status":"succeeded","created_at":"2026-05-14T15:25:47Z","query":"Open browser and go to google.com"}]}}`},
			{Stdout: `{"ok":true,"data":{"events":[{"seq":1,"kind":"step_update","data":{"status":"completed","step_id":"step_0","step_text":"Open a new browser session and navigate to https://www.google.com","timestamp":"2026-05-14T15:26:12Z"}},{"seq":2,"kind":"step_checkpoint","data":{"status":"completed","step_id":"step_0","timestamp":"2026-05-14T15:26:12Z"}}]}}`},
		},
	}

	data, err := NewManagedSandboxLogSource("demo", runtime).Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if len(data.Executions) != 1 {
		t.Fatalf("len(Executions) = %d, want 1", len(data.Executions))
	}
	if data.Executions[0].Status != "completed" {
		t.Fatalf("Executions[0].Status = %q, want %q", data.Executions[0].Status, "completed")
	}
}

func TestManagedSandboxLogSourceLoadsCodexActiveTaskLogs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := sandbox.NewStore(config.SandboxesPath())
	if err := store.UpsertSandbox(sandbox.Record{ID: "demo", Mode: "managed", AgentRuntime: "codex", ActiveTaskID: "task-1", ActiveTaskRunsDir: "/runs"}); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeManagedRuntime{results: []openshell.Result{
		{Stdout: `{"ok":true,"data":{"events":[{"seq":1,"kind":"audit","data":{"timestamp":"2026-10-14T12:00:00Z","source":"codex.stdout","event":"item.completed","item":{"text":"verified message"}}}]}}`},
		{Stdout: `{"ok":true,"data":{"tasks":[]}}`},
	}}
	data, err := NewManagedSandboxLogSource("demo", runtime).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(data.ContainerLines) != 1 {
		t.Fatalf("expected one event row: %#v", data.ContainerLines)
	}
	for _, want := range []string{"2026-10-14T12:00:00Z", "codex.stdout", "verified message"} {
		if !strings.Contains(data.ContainerLines[0], want) {
			t.Fatalf("missing %q: %s", want, data.ContainerLines[0])
		}
	}
	if data.ContainerNote != "Showing events for task: task-1" {
		t.Fatal(data.ContainerNote)
	}
	got := strings.Join(runtime.argsHistory[0], " ")
	if !strings.Contains(got, "events --task-id task-1") || !strings.Contains(got, "/runs") || strings.Contains(got, "manifest.json") {
		t.Fatal(got)
	}
}

func TestManagedSandboxLogSourceWithoutActiveTask(t *testing.T) {
	for _, agentRuntime := range []string{"native", "codex"} {
		for _, empty := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/empty=%v", agentRuntime, empty), func(t *testing.T) {
				testManagedLogSourceWithoutActiveTask(t, agentRuntime, empty)
			})
		}
	}
}

func testManagedLogSourceWithoutActiveTask(t *testing.T, agentRuntime string, empty bool) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	store := sandbox.NewStore(config.SandboxesPath())
	if err := store.UpsertSandbox(sandbox.Record{ID: "demo", Mode: "managed", AgentRuntime: agentRuntime}); err != nil {
		t.Fatal(err)
	}
	results := idleTaskResults(agentRuntime, empty)
	runtime := &fakeManagedRuntime{results: results}
	data, err := NewManagedSandboxLogSource("demo", runtime).Load()
	if err != nil {
		t.Fatal(err)
	}
	if data.ContainerNote != "No active task: showing events from all persisted tasks." {
		t.Fatal(data.ContainerNote)
	}
	want := 2
	if empty {
		want = 0
	}
	if len(data.ContainerLines) != want || len(data.Executions) != want {
		t.Fatalf("unexpected dataset: %#v", data)
	}
	if !empty && (!strings.Contains(data.ContainerLines[0], "history-a") || !strings.Contains(data.ContainerLines[1], "history-b")) {
		t.Fatal(data.ContainerLines)
	}
	assertTaskQueriesHaveIDs(t, runtime.argsHistory)
	record, err := store.GetSandbox("demo")
	if err != nil || record.ActiveTaskID != "" {
		t.Fatalf("viewer mutated active task: %#v %v", record, err)
	}
}

func idleTaskResults(agentRuntime string, empty bool) []openshell.Result {
	results := []openshell.Result{}
	if agentRuntime == "native" {
		results = append(results, openshell.Result{Stdout: "usage: noca_agent --mcp-registry PATH"})
	}
	if empty {
		results = append(results, openshell.Result{Stdout: `{"ok":true,"data":{"tasks":[]}}`})
	} else {
		results = append(results,
			openshell.Result{Stdout: `{"ok":true,"data":{"tasks":[{"task_id":"task-a","status":"succeeded"},{"task_id":"task-b","status":"stopped"}]}}`},
			openshell.Result{Stdout: `{"ok":true,"data":{"events":[{"seq":1,"kind":"audit","data":{"timestamp":"2026-10-14T10:00:00Z","message":"history-a"}}]}}`},
			openshell.Result{Stdout: `{"ok":true,"data":{"events":[{"seq":2,"kind":"audit","data":{"timestamp":"2026-10-14T11:00:00Z","message":"history-b"}}]}}`})
	}

	return results
}

func assertTaskQueriesHaveIDs(t *testing.T, history [][]string) {
	t.Helper()
	for _, args := range history {
		for i, arg := range args {
			if arg == "--task-id" && (i+1 == len(args) || args[i+1] == "") {
				t.Fatalf("empty task query: %v", args)
			}
		}
	}
}

func TestSimulatedSandboxLogSourceLoadReadsMultipleExecutionFiles(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "demo")

	mustWriteFile(t, filepath.Join(sandboxDir, "container.log"), "booting\nready\n")
	mustWriteFile(t, filepath.Join(sandboxDir, "executions", "task-123.ndjson"), strings.Join([]string{
		`{"type":"task_started","ts":"2026-04-07T12:00:00Z","level":"INFO","message":"workflow started","source":"workflow","agent":"default","workflow_context":{"task_id":"task-123"}}`,
		`{"type":"task_completed","ts":"2026-04-07T12:00:05Z","level":"INFO","message":"workflow completed","source":"workflow","agent":"default","workflow_context":{"task_id":"task-123"}}`,
	}, "\n"))
	mustWriteFile(t, filepath.Join(sandboxDir, "executions", "task-456.ndjson"), strings.Join([]string{
		`{"type":"task_started","ts":"2026-04-07T12:10:00Z","level":"INFO","message":"tool retry","source":"executor","agent":"default","workflow_context":{"task_id":"task-456"}}`,
	}, "\n"))

	data, err := NewSimulatedSandboxLogSource(root, "demo").Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if len(data.Executions) != 2 {
		t.Fatalf("len(Executions) = %d, want 2", len(data.Executions))
	}

	if data.Executions[0].ID != "task-456" {
		t.Fatalf("Executions[0].ID = %q, want %q", data.Executions[0].ID, "task-456")
	}

	if got := len(data.AllExecutionEvents()); got != 3 {
		t.Fatalf("len(AllExecutionEvents()) = %d, want 3", got)
	}
}

func TestBuildExecutionRunDerivesMetadata(t *testing.T) {
	run := BuildExecutionRun("task-123", []ExecutionEvent{
		{Type: "task_started", Timestamp: "2026-04-07T12:00:00Z", Message: "open settings page"},
		{Type: "task_completed", Timestamp: "2026-04-07T12:00:05Z", Message: "completed successfully"},
	})

	if run.StartedAt != "2026-04-07T12:00:00Z" {
		t.Fatalf("StartedAt = %q, want %q", run.StartedAt, "2026-04-07T12:00:00Z")
	}
	if run.Status != "completed" {
		t.Fatalf("Status = %q, want %q", run.Status, "completed")
	}
	if run.Summary != "open settings page" {
		t.Fatalf("Summary = %q, want %q", run.Summary, "open settings page")
	}
}

func TestBuildExecutionRunDerivesCancelledAndFatalStatus(t *testing.T) {
	cancelled := BuildExecutionRun("task-cancelled", []ExecutionEvent{
		{Type: "task_started", Timestamp: "2026-04-07T12:00:00Z"},
		{Type: "task_cancelled", Timestamp: "2026-04-07T12:00:05Z"},
	})
	if cancelled.Status != "cancelled" {
		t.Fatalf("cancelled.Status = %q, want %q", cancelled.Status, "cancelled")
	}

	fatal := BuildExecutionRun("task-fatal", []ExecutionEvent{
		{Type: "task_started", Timestamp: "2026-04-07T12:10:00Z"},
		{Type: "fatal", Timestamp: "2026-04-07T12:10:05Z"},
	})
	if fatal.Status != "fatal" {
		t.Fatalf("fatal.Status = %q, want %q", fatal.Status, "fatal")
	}
}

func TestBuildExecutionRunDerivesRunningForNonTerminalRun(t *testing.T) {
	run := BuildExecutionRun("task-running", []ExecutionEvent{
		{Type: "task_started", Timestamp: "2026-04-07T12:00:00Z"},
		{Type: "log", Timestamp: "2026-04-07T12:00:01Z", Message: "still working"},
	})

	if run.Status != "running" {
		t.Fatalf("Status = %q, want %q", run.Status, "running")
	}
}

func TestBuildExecutionRunPrefersTaskStartedTimestamp(t *testing.T) {
	run := BuildExecutionRun("task-123", []ExecutionEvent{
		{Type: "session_init", Timestamp: "2026-04-07T11:59:59Z"},
		{Type: "task_started", Timestamp: "2026-04-07T12:00:00Z"},
		{Type: "task_completed", Timestamp: "2026-04-07T12:00:05Z"},
	})

	if run.StartedAt != "2026-04-07T12:00:00Z" {
		t.Fatalf("StartedAt = %q, want %q", run.StartedAt, "2026-04-07T12:00:00Z")
	}
}

func TestMergeExecutionRunsOrdersEventsChronologically(t *testing.T) {
	runs := []ExecutionRun{
		{
			ID: "task-123",
			Events: []ExecutionEvent{
				{Timestamp: "2026-04-07T12:10:00Z", Message: "later"},
			},
		},
		{
			ID: "task-456",
			Events: []ExecutionEvent{
				{Timestamp: "2026-04-07T12:00:00Z", Message: "earlier"},
			},
		},
	}

	rows := MergeExecutionRuns(runs)
	if len(rows) != 2 {
		t.Fatalf("len(MergeExecutionRuns()) = %d, want 2", len(rows))
	}
	if rows[0].ExecutionID != "task-456" {
		t.Fatalf("rows[0].ExecutionID = %q, want %q", rows[0].ExecutionID, "task-456")
	}
	if rows[1].ExecutionID != "task-123" {
		t.Fatalf("rows[1].ExecutionID = %q, want %q", rows[1].ExecutionID, "task-123")
	}
}

func TestLoadExecutionRunsBreaksTiesByExecutionID(t *testing.T) {
	root := t.TempDir()
	executionsDir := filepath.Join(root, "demo", "executions")

	mustWriteFile(t, filepath.Join(executionsDir, "task-123.ndjson"), strings.Join([]string{
		`{"type":"task_started","ts":"2026-04-07T12:00:00Z","message":"one"}`,
	}, "\n"))
	mustWriteFile(t, filepath.Join(executionsDir, "task-456.ndjson"), strings.Join([]string{
		`{"type":"task_started","ts":"2026-04-07T12:00:00Z","message":"two"}`,
	}, "\n"))

	runs, err := loadExecutionRuns(executionsDir)
	if err != nil {
		t.Fatalf("loadExecutionRuns() returned error: %v", err)
	}

	if len(runs) != 2 {
		t.Fatalf("len(loadExecutionRuns()) = %d, want 2", len(runs))
	}

	if runs[0].ID != "task-456" {
		t.Fatalf("runs[0].ID = %q, want %q", runs[0].ID, "task-456")
	}

	if runs[1].ID != "task-123" {
		t.Fatalf("runs[1].ID = %q, want %q", runs[1].ID, "task-123")
	}
}

func TestDatasetAllExecutionEventsOrdersRunsOldestToNewestForFlatView(t *testing.T) {
	data := Dataset{
		Executions: []ExecutionRun{
			{
				ID: "task-456",
				Events: []ExecutionEvent{
					{Message: "new-start"},
					{Message: "new-done"},
				},
			},
			{
				ID: "task-123",
				Events: []ExecutionEvent{
					{Message: "old-start"},
					{Message: "old-done"},
				},
			},
		},
	}

	events := data.AllExecutionEvents()
	if len(events) != 4 {
		t.Fatalf("len(AllExecutionEvents()) = %d, want 4", len(events))
	}

	if got := events[0].Message; got != "old-start" {
		t.Fatalf("AllExecutionEvents()[0].Message = %q, want %q", got, "old-start")
	}

	if got := events[3].Message; got != "new-done" {
		t.Fatalf("AllExecutionEvents()[3].Message = %q, want %q", got, "new-done")
	}
}

func TestSimulatedSandboxLogSourceLoadAllowsEmptyExecutionsDirectory(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "empty-executions")

	mustWriteFile(t, filepath.Join(sandboxDir, "container.log"), "")
	if err := os.MkdirAll(filepath.Join(sandboxDir, "executions"), 0o755); err != nil {
		t.Fatalf("MkdirAll(executions): %v", err)
	}

	data, err := NewSimulatedSandboxLogSource(root, "empty-executions").Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if len(data.Executions) != 0 {
		t.Fatalf("len(Executions) = %d, want 0", len(data.Executions))
	}
}

func TestSimulatedSandboxLogSourceLoadFailsWhenExecutionsDirectoryIsMissing(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "missing-executions")

	mustWriteFile(t, filepath.Join(sandboxDir, "container.log"), "booting\n")

	_, err := NewSimulatedSandboxLogSource(root, "missing-executions").Load()
	if err == nil {
		t.Fatal("Load() error = nil, want missing executions directory error")
	}

	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error %v does not wrap os.ErrNotExist", err)
	}
}

func TestSimulatedSandboxLogSourceLoadFailsWhenContainerLogIsMissing(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "missing-container")

	mustWriteFile(t, filepath.Join(sandboxDir, "executions", "task-123.ndjson"), `{"type":"log","ts":"2026-04-07T12:00:00Z","level":"INFO","message":"hello"}`)

	source := NewSimulatedSandboxLogSource(root, "missing-container")

	_, err := source.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want missing container log error")
	}

	if !strings.Contains(err.Error(), "missing-container") {
		t.Fatalf("error %q does not mention sandbox target", err)
	}

	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error %v does not wrap os.ErrNotExist", err)
	}
}

func TestLoadExecutionEventsFileReportsLineNumberForMalformedJSON(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "execution.ndjson")

	mustWriteFile(t, path, strings.Join([]string{
		`{"type":"log","ts":"2026-04-07T12:00:00Z","level":"INFO","message":"good"}`,
		`{"type":"log","ts":"2026-04-07T12:00:01Z","level":"INFO","message":`,
	}, "\n"))

	_, err := LoadExecutionEventsFile(path)
	if err == nil {
		t.Fatal("LoadExecutionEventsFile() error = nil, want parse error")
	}

	if !strings.Contains(err.Error(), ":2:") {
		t.Fatalf("error %q does not include the malformed line number", err)
	}
}

func TestFormatExecutionEventRowIncludesTimestampSourceAgentAndMessage(t *testing.T) {
	row := FormatExecutionEventRow(ExecutionEvent{
		Timestamp: "2026-04-07T12:00:00Z",
		Level:     "INFO",
		Source:    "workflow",
		Agent:     "default",
		Message:   "workflow started",
	})

	if row != "2026-04-07T12:00:00Z INFO workflow default workflow started" {
		t.Fatalf("FormatExecutionEventRow() = %q", row)
	}
}

func TestFormatExecutionEventDetailsIncludesStructuredFields(t *testing.T) {
	lines := FormatExecutionEventDetails("task-123", ExecutionEvent{
		Type:      "task_started",
		Timestamp: "2026-04-07T12:00:00Z",
		Level:     "INFO",
		Source:    "workflow",
		Agent:     "default",
		RawType:   "workflow_start",
		Message:   "Summarize the repository architecture and key commands.",
		WorkflowContext: map[string]any{
			"task_id":  "task-123",
			"job":      "repo-walkthrough",
			"attempt":  1,
			"priority": "high",
		},
	})

	wantLines := []string{
		"Execution: task-123",
		"Execution Event",
		"Timestamp: 2026-04-07T12:00:00Z",
		"Level: INFO",
		"Source: workflow",
		"Agent: default",
		"Type: task_started",
		"Raw Type: workflow_start",
		"Task ID: task-123",
		"",
		"Message:",
		"Summarize the repository architecture and key commands.",
		"",
		"Workflow Context:",
		"attempt: 1",
		"job: repo-walkthrough",
		"priority: high",
	}

	if !reflect.DeepEqual(lines, wantLines) {
		t.Fatalf("FormatExecutionEventDetails() = %#v, want %#v", lines, wantLines)
	}
}

func TestSimulatedSandboxLogSourceLoadAllowsEmptyFiles(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "empty")

	mustWriteFile(t, filepath.Join(sandboxDir, "container.log"), "")
	mustWriteFile(t, filepath.Join(sandboxDir, "executions", "empty.ndjson"), "")

	source := NewSimulatedSandboxLogSource(root, "empty")

	data, err := source.Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if len(data.ContainerLines) != 0 {
		t.Fatalf("len(ContainerLines) = %d, want 0", len(data.ContainerLines))
	}

	if len(data.Executions) != 1 {
		t.Fatalf("len(Executions) = %d, want 1", len(data.Executions))
	}

	if len(data.AllExecutionEvents()) != 0 {
		t.Fatalf("len(AllExecutionEvents()) = %d, want 0", len(data.AllExecutionEvents()))
	}
}

func TestSimulatedSandboxLogSourceLoadRejectsEscapingTargets(t *testing.T) {
	root := t.TempDir()

	for _, target := range []string{"demo/../other", "../escape", "/tmp/outside"} {
		t.Run(target, func(t *testing.T) {
			source := NewSimulatedSandboxLogSource(root, target)

			_, err := source.Load()
			if err == nil {
				t.Fatal("Load() error = nil, want boundary error")
			}

			if !strings.Contains(err.Error(), "invalid sandbox target") {
				t.Fatalf("error %q does not report invalid sandbox target", err)
			}
		})
	}
}

func TestSimulatedSandboxLogSourceLoadHandlesLongContainerAndExecutionLines(t *testing.T) {
	root := t.TempDir()
	sandboxDir := filepath.Join(root, "long")

	longContainerLine := strings.Repeat("c", 70*1024)
	longMessage := strings.Repeat("m", 70*1024)

	mustWriteFile(t, filepath.Join(sandboxDir, "container.log"), longContainerLine+"\n")
	mustWriteFile(t, filepath.Join(sandboxDir, "executions", "long.ndjson"), `{"type":"log","ts":"2026-04-07T12:00:00Z","level":"INFO","message":"`+longMessage+`","source":"workflow","agent":"default","raw_type":"workflow_start"}`)

	source := NewSimulatedSandboxLogSource(root, "long")

	data, err := source.Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if len(data.ContainerLines) != 1 {
		t.Fatalf("len(ContainerLines) = %d, want 1", len(data.ContainerLines))
	}

	if got := data.ContainerLines[0]; got != longContainerLine {
		t.Fatalf("ContainerLines[0] length = %d, want %d", len(got), len(longContainerLine))
	}

	if len(data.Executions) != 1 {
		t.Fatalf("len(Executions) = %d, want 1", len(data.Executions))
	}

	if got := data.AllExecutionEvents()[0].Message; got != longMessage {
		t.Fatalf("AllExecutionEvents()[0].Message length = %d, want %d", len(got), len(longMessage))
	}
}

func mustWriteFile(t *testing.T, path, contents string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}

	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}
