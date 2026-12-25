// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package logview

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"ansy/oca/internal/config"
	"ansy/oca/internal/harnesscli"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/sandboxpkg"
)

// DatasetLoader loads a log dataset for display.
type DatasetLoader interface {
	Load() (Dataset, error)
}

type ManagedCommandRunner interface {
	Run(context.Context, ...string) (openshell.Result, error)
}

// ManagedSandboxLogSource loads persisted task events from a managed sandbox.
type ManagedSandboxLogSource struct {
	target  string
	runtime ManagedCommandRunner
}

type managedTaskListResponse struct {
	Tasks []struct {
		TaskID    string `json:"task_id"`
		State     string `json:"state"`
		CreatedAt string `json:"created_at"`
	} `json:"tasks"`
}

func NewManagedSandboxLogSource(target string, runtime ManagedCommandRunner) *ManagedSandboxLogSource {
	return &ManagedSandboxLogSource{target: target, runtime: runtime}
}

func (s *ManagedSandboxLogSource) Load() (Dataset, error) {
	record, err := sandbox.NewStore(config.SandboxesPath()).GetSandbox(s.target)
	if err != nil {
		return Dataset{}, err
	}
	if err := sandboxpkg.ValidateRuntime(record.AgentRuntime); err != nil {
		return Dataset{}, err
	}

	client := harnesscli.Client{Runtime: s.runtime, AgentRuntime: record.AgentRuntime}
	ctx := context.Background()
	output := ""
	// A stopped task clears the active pointer, but its SQLite events remain.
	// Shared Store log queries require a task ID; load history below when idle.
	if strings.TrimSpace(record.ActiveTaskID) != "" {
		output, err = client.Logs(ctx, s.target, record.ActiveTaskID, record.ActiveTaskRunsDir, record.AgentRuntime, 0)
		if err != nil {
			return Dataset{}, fmt.Errorf("load managed sandbox %q logs: %w", s.target, err)
		}
	}

	executions, err := loadManagedExecutionRuns(ctx, client, s.target, record.ActiveTaskRunsDir)
	if err != nil {
		return Dataset{}, fmt.Errorf("load managed sandbox %q executions: %w", s.target, err)
	}

	return Dataset{
		Target:         s.target,
		ContainerNote:  managedContainerNote(record.ActiveTaskID),
		ContainerLines: managedContainerLines(output, executions, strings.TrimSpace(record.ActiveTaskID) == ""),
		Executions:     executions,
	}, nil
}

func managedContainerLines(output string, executions []ExecutionRun, allTasks bool) []string {
	output = strings.TrimRight(output, "\n")
	lines := []string{}
	if allTasks {
		for i := len(executions) - 1; i >= 0; i-- {
			for _, event := range executions[i].Events {
				lines = append(lines, FormatExecutionEventRow(event))
			}
		}
	}
	if output != "" {
		if events, err := decodeManagedExecutionEvents(json.RawMessage(output)); err == nil {
			for _, event := range events {
				lines = append(lines, FormatExecutionEventRow(event))
			}
		} else {
			lines = strings.Split(output, "\n")
		}
	}

	return lines
}

func managedContainerNote(taskID string) string {
	if strings.TrimSpace(taskID) == "" {
		return "No active task: showing events from all persisted tasks."
	}
	return "Showing events for task: " + taskID
}

func loadManagedExecutionRuns(ctx context.Context, client harnesscli.Client, target, runsDir string) ([]ExecutionRun, error) {
	raw, err := client.List(ctx, target, runsDir)
	if err != nil {
		return nil, fmt.Errorf("list harness tasks: %w", err)
	}

	var response managedTaskListResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("decode harness task list: %w", err)
	}

	seen := make(map[string]struct{}, len(response.Tasks))
	executions := make([]ExecutionRun, 0, len(response.Tasks))
	for _, task := range response.Tasks {
		taskID := strings.TrimSpace(task.TaskID)
		if taskID == "" {
			continue
		}
		if _, ok := seen[taskID]; ok {
			continue
		}
		seen[taskID] = struct{}{}

		rawEvents, err := client.Events(ctx, target, taskID, 0, runsDir)
		if err != nil {
			return nil, fmt.Errorf("load events for task %q: %w", taskID, err)
		}
		events, err := decodeManagedExecutionEvents(rawEvents)
		if err != nil {
			return nil, fmt.Errorf("decode events for task %q: %w", taskID, err)
		}
		run := BuildExecutionRun(taskID, events)
		if state := strings.TrimSpace(task.State); state != "" {
			run.Status = state
		}
		if run.StartedAt == "" {
			run.StartedAt = strings.TrimSpace(task.CreatedAt)
		}
		executions = append(executions, run)
	}

	sortExecutionRuns(executions)
	return executions, nil
}

func decodeManagedExecutionEvents(raw json.RawMessage) ([]ExecutionEvent, error) {
	var events []ExecutionEvent
	if err := json.Unmarshal(raw, &events); err == nil {
		return events, nil
	}

	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	taskID := managedExecutionTaskID(envelope["task_id"])
	eventsRaw, ok := envelope["events"]
	if !ok {
		return nil, fmt.Errorf("missing events field")
	}
	if string(eventsRaw) == "null" {
		return []ExecutionEvent{}, nil
	}
	if err := json.Unmarshal(eventsRaw, &events); err != nil {
		return nil, err
	}
	applyManagedExecutionTaskID(events, taskID)
	return events, nil
}

func managedExecutionTaskID(raw json.RawMessage) string {
	var decoded string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return ""
	}
	return strings.TrimSpace(decoded)
}

func applyManagedExecutionTaskID(events []ExecutionEvent, taskID string) {
	if taskID == "" {
		return
	}
	for i := range events {
		if events[i].WorkflowContext == nil {
			events[i].WorkflowContext = make(map[string]any)
		}
		if _, ok := events[i].WorkflowContext["task_id"]; !ok {
			events[i].WorkflowContext["task_id"] = taskID
		}
	}
}

func sortExecutionRuns(executions []ExecutionRun) {
	sort.SliceStable(executions, func(i, j int) bool {
		if executions[i].StartedAt == executions[j].StartedAt {
			return executions[i].ID > executions[j].ID
		}
		return executions[i].StartedAt > executions[j].StartedAt
	})
}

// ExecutionRun groups one execution file and its parsed events.
type ExecutionRun struct {
	ID         string
	Events     []ExecutionEvent
	StartedAt  string
	Status     string
	EventCount int
	Summary    string
}

// Dataset groups the container transcript and execution runs for one sandbox target.
type Dataset struct {
	Target         string
	ContainerNote  string
	ContainerLines []string
	Executions     []ExecutionRun
}

// AllExecutionEvents flattens the dataset's execution runs into a single event stream.
func (d Dataset) AllExecutionEvents() []ExecutionEvent {
	total := 0
	for _, execution := range d.Executions {
		total += len(execution.Events)
	}

	events := make([]ExecutionEvent, 0, total)
	// Keep the legacy flat execution view oldest-to-newest so auto-scroll still lands
	// on the latest events even though runs are stored newest-first.
	for i := len(d.Executions) - 1; i >= 0; i-- {
		events = append(events, d.Executions[i].Events...)
	}
	return events
}
