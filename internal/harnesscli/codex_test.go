// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"encoding/json"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
)

func TestCodexStartAcknowledgesLaunchedProcess(t *testing.T) {
	for _, dead := range []bool{false, true} {
		runner := &nativeStartupTestRunner{t: t, dead: dead, codex: true}
		client := &Client{AgentRuntime: sandboxpkg.RuntimeCodex, Runtime: runner}
		err := client.Start(t.Context(), "sbx", "t1", "query", "")
		if dead {
			if err == nil || !strings.Contains(err.Error(), "invalid_configuration") {
				t.Fatalf("dead launcher: %v", err)
			}
		} else if err != nil || runner.eventReads != 2 {
			t.Fatalf("startup acknowledgment: reads=%d, error=%v", runner.eventReads, err)
		}
	}
}

func TestCodexResumeUsesHarnessAndEventCursor(t *testing.T) {
	client := &Client{AgentRuntime: sandboxpkg.RuntimeCodex, Runtime: nativeTestRunner(func(args []string) (openshell.Result, error) {
		command, _ := nativeTestCommand(args)
		if command == "status" {
			return nativeResponse(`{"status":"paused"}`), nil
		}
		return nativePaginationTestPage(args)
	})}
	args, cursor, err := client.nativeStartArgs(t.Context(), "sbx", "t1", "", "/runs")
	if err != nil {
		t.Fatal(err)
	}
	want := "python3 /app/run_with_harness.py --config /app/config/config.toml --state-dir /runs resume --task-id t1"
	if strings.Join(args, " ") != want || cursor != 1002 {
		t.Fatalf("resume args=%v, cursor=%d", args, cursor)
	}
}

func TestCodexStopWaitsForPersistedState(t *testing.T) {
	for _, state := range []string{"stopped", "interrupted"} {
		client := &Client{AgentRuntime: sandboxpkg.RuntimeCodex, Runtime: nativeStopTestRunner(t, state)}
		err := client.Stop(t.Context(), "sbx", "t1", "")
		if (state == "stopped") != (err == nil) {
			t.Fatalf("state=%s, error=%v", state, err)
		}
	}
}

func TestCodexLogsPaginateAndKeepLatestEvents(t *testing.T) {
	client := &Client{AgentRuntime: sandboxpkg.RuntimeCodex, Runtime: nativeTestRunner(nativePaginationTestPage)}
	output, err := client.Logs(t.Context(), "sbx", "t1", "/runs", sandboxpkg.RuntimeCodex, 2)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Events []nativeEvent `json:"events"`
	}
	if err := json.Unmarshal([]byte(output), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Events) != 2 || data.Events[0].Seq != 1001 || data.Events[1].Seq != 1002 {
		t.Fatal(output)
	}
}

func TestCodexCatalogUsesHarness(t *testing.T) {
	client := &Client{AgentRuntime: sandboxpkg.RuntimeCodex, Runtime: nativeTestRunner(func(args []string) (openshell.Result, error) {
		command, _ := nativeTestCommand(args)
		if command != "tools" || !strings.Contains(strings.Join(args, " "), "python3 /app/run_with_harness.py --config") {
			t.Fatalf("catalog command: %v", args)
		}
		return nativeResponse(`{"tools":["computer","browser","terminal"]}`), nil
	})}
	raw, err := client.ToolCatalog(t.Context(), "sbx", false)
	if err != nil || !strings.Contains(string(raw), `"computer"`) {
		t.Fatalf("catalog=%s, error=%v", raw, err)
	}
}

func TestCodexSharedStoreReadAndControlCommands(t *testing.T) {
	client := &Client{AgentRuntime: sandboxpkg.RuntimeCodex, Runtime: nativeTestRunner(func(args []string) (openshell.Result, error) {
		command, _ := nativeTestCommand(args)
		switch command {
		case "list":
			return nativeResponse(`{"tasks":[{"task_id":"t1","status":"succeeded","query":"original"}]}`), nil
		case "status", "result":
			return nativeResponse(`{"status":"succeeded","query":"original","requests":[{"id":"r1","kind":"input","message":"question"}]}`), nil
		case "pause":
			return nativeResponse(`{"status":"pausing"}`), nil
		default:
			t.Fatalf("unexpected command: %v", args)
			return openshell.Result{}, nil
		}
	})}
	checks := []struct {
		name string
		run  func() (json.RawMessage, error)
		want string
	}{
		{"list", func() (json.RawMessage, error) { return client.List(t.Context(), "sbx", "") }, `"state":"completed"`},
		{"result", func() (json.RawMessage, error) { return client.Result(t.Context(), "sbx", "t1", "") }, `"original_query":"original"`},
		{"feedback list", func() (json.RawMessage, error) { return client.FeedbackList(t.Context(), "sbx", "t1", "") }, `"request_id":"r1"`},
		{"feedback show", func() (json.RawMessage, error) { return client.FeedbackShow(t.Context(), "sbx", "t1", "r1", "") }, `"message":"question"`},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			raw, err := check.run()
			if err != nil || !strings.Contains(string(raw), check.want) {
				t.Fatalf("response=%s, error=%v", raw, err)
			}
		})
	}
	if err := client.Pause(t.Context(), "sbx", "t1", ""); err != nil {
		t.Fatal(err)
	}
	if err := client.Destroy(t.Context(), "sbx", "t1", ""); err == nil {
		t.Fatal("Codex destroy must be unsupported")
	}
}
