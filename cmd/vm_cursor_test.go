// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/vmdashboard"
)

// fakeCursorClient serves synthetic task-event pages keyed by the
// polling cursor, standing in for the sandbox exec read path.
type fakeCursorClient struct {
	mu    sync.Mutex
	pages map[int]string
	calls []int
}

func (f *fakeCursorClient) EventsAfter(_ context.Context, _, _ string, after, _ int, _ string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, after)
	if page, ok := f.pages[after]; ok {
		return json.RawMessage(page), nil
	}
	return json.RawMessage(`{"task_id":"task-synthetic","events":[]}`), nil
}

func syntheticClickPage(seq int, at string, x, y int) string {
	return fmt.Sprintf(`{"task_id":"task-synthetic","events":[
		{"seq":%d,"kind":"audit","data":{"event":"tool_finished","tool":"computer_action","timestamp":%q,
		 "result":{"ok":true,"data":{"results":[
			{"index":0,"action":"click","dispatched":true,
			 "execution":{"status":"dispatched","desktop_coordinates":{"x":%d,"y":%d},"system_pointer_moved":true}}
		 ]}}}}]}`, seq, at, x, y)
}

func TestVMCursorSourceSuppressesHistoryAndStreamsNewActions(t *testing.T) {
	now := time.Date(2026, 12, 25, 6, 0, 10, 0, time.UTC)
	client := &fakeCursorClient{pages: map[int]string{
		// First page is history: an old click must not replay as live.
		0: syntheticClickPage(4, "2026-12-25T05:59:00Z", 100, 100),
		// Next poll returns a fresh click.
		4: syntheticClickPage(5, "2026-12-25T06:00:09Z", 960, 540),
	}}
	source := &vmCursorSource{
		listSandboxes: func() ([]sandbox.Record, error) {
			return []sandbox.Record{{
				ID: "sandbox-alpha", LinkedVM: "vm-alpha",
				ActiveTaskID: "task-synthetic", ActiveTaskRunsDir: "/app/.oca_runs",
			}}, nil
		},
		newClient:    func(sandbox.Record) (cursorEventClient, error) { return client, nil },
		pollInterval: time.Millisecond,
		errorBackoff: time.Millisecond,
		now:          func() time.Time { return now },
		clients:      make(map[string]cursorEventClient),
		sequences:    make(map[string]int),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var statuses []string
	var events []vmdashboard.CursorEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = source.WatchCursor(ctx, "vm-alpha", func(message any) {
			mu.Lock()
			defer mu.Unlock()
			switch m := message.(type) {
			case vmdashboard.CursorStatus:
				statuses = append(statuses, m.State)
			case vmdashboard.CursorEvent:
				events = append(events, m)
				if len(events) == 1 {
					cancel()
				}
			}
		})
	}()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 {
		t.Fatalf("events = %+v, want exactly the fresh click", events)
	}
	if events[0].Action != "click" || events[0].X != 960 || events[0].Y != 540 || events[0].Seq != 5 {
		t.Fatalf("event = %+v, want fresh click at 960,540 seq 5", events[0])
	}
	if len(statuses) == 0 || statuses[0] != "watching" {
		t.Fatalf("statuses = %v, want watching first", statuses)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.calls) < 2 || client.calls[0] != 0 || client.calls[1] != 4 {
		t.Fatalf("poll cursors = %v, want [0 4 ...]", client.calls)
	}
}

func TestVMCursorSourceWaitsWithoutLinkedTask(t *testing.T) {
	source := &vmCursorSource{
		listSandboxes: func() ([]sandbox.Record, error) {
			return []sandbox.Record{{ID: "sandbox-alpha", LinkedVM: "vm-other"}}, nil
		},
		newClient: func(sandbox.Record) (cursorEventClient, error) {
			t.Error("newClient called without a linked active task")
			return nil, nil
		},
		pollInterval: time.Millisecond,
		errorBackoff: time.Millisecond,
		now:          time.Now,
		clients:      make(map[string]cursorEventClient),
		sequences:    make(map[string]int),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var statuses []string
	if err := source.WatchCursor(ctx, "vm-alpha", func(message any) {
		if status, ok := message.(vmdashboard.CursorStatus); ok {
			statuses = append(statuses, status.State)
		}
	}); err != nil {
		t.Fatalf("WatchCursor() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0] != "waiting" {
		t.Fatalf("statuses = %v, want a single waiting status", statuses)
	}
}
