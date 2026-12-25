// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ansy/oca/internal/vm"
)

// Synthetic task-event pages shaped like the agent's persisted audit
// events (harnesscli envelope around store events). No real task data.
const syntheticCursorPage = `{
  "task_id": "task-synthetic",
  "events": [
    {"seq": 1, "kind": "created", "data": {"mode": "task"}},
    {"seq": 2, "kind": "audit", "data": {
      "event": "tool_finished", "tool": "computer", "timestamp": "2026-12-25T06:00:00Z",
      "result": {"ok": true, "data": {"virtual_screen_bounds_desktop_px": {"x": 0, "y": 0, "width": 1920, "height": 1080},
        "displays": [{"display_id": "main", "bounds_desktop_px": {"x": 0, "y": 0, "width": 1920, "height": 1080}, "scale": 1, "primary": true}],
        "coordinate_unit": "desktop_px"}}
    }},
    {"seq": 3, "kind": "audit", "data": {
      "event": "tool_started", "tool": "computer_action", "timestamp": "2026-12-25T06:00:01Z",
      "arguments": {"state_id": "s1", "actions": [{"action": "click", "target": {"point": {"space": "capture_px", "x": 10, "y": 10}}}]}
    }},
    {"seq": 4, "kind": "audit", "data": {
      "event": "tool_finished", "tool": "computer_action", "timestamp": "2026-12-25T06:00:02Z",
      "result": {"ok": true, "data": {"results": [
        {"index": 0, "action": "move_pointer", "admitted": true, "grounded": true, "dispatched": true,
         "execution": {"status": "dispatched", "desktop_coordinates": {"x": 480, "y": 270}, "system_pointer_moved": true}},
        {"index": 1, "action": "click", "admitted": true, "grounded": true, "dispatched": true,
         "execution": {"status": "dispatched", "desktop_coordinates": {"x": 960, "y": 540}, "system_pointer_moved": true},
         "successor": {"state_id": "s2", "lane": "visual", "visual": {"geometry": {
           "image_width_px": 1920, "image_height_px": 1080,
           "capture_bounds_desktop_px": {"x": 0, "y": 0, "width": 1920, "height": 1080}}}}},
        {"index": 2, "action": "click", "admitted": false, "grounded": false, "dispatched": false,
         "execution": {"status": "not_run", "desktop_coordinates": {"x": 1, "y": 1}, "system_pointer_moved": false}},
        {"index": 3, "action": "press", "admitted": true, "grounded": true, "dispatched": true,
         "execution": {"status": "dispatched", "desktop_coordinates": {"x": 100, "y": 100}, "system_pointer_moved": false}}
      ]}}
    }},
    {"seq": 5, "kind": "audit", "data": {
      "event": "tool_finished", "tool": "computer", "timestamp": "2026-12-25T06:00:03Z",
      "result": {"ok": true, "data": {"state": {
        "header": {"state_id": "s3", "lane": "visual"},
        "geometry": {"image_width_px": 1920, "image_height_px": 1080,
          "capture_bounds_desktop_px": {"x": 0, "y": 0, "width": 1920, "height": 1080}},
        "cursor": {"system_cursor_included": false, "cursor_position_desktop_px": {"x": 960, "y": 540}, "composition_confirmed": true}
      }}}
    }},
    {"seq": 6, "kind": "audit", "data": {
      "event": "tool_finished", "tool": "browser", "timestamp": "2026-12-25T06:00:04Z",
      "result": {"ok": true, "data": {"results": [
        {"action": "click", "dispatched": true, "execution": {"status": "dispatched", "desktop_coordinates": {"x": 5, "y": 5}}}
      ]}}
    }}
  ]
}`

func TestCursorExtractorReadsRealPointerEventsOnly(t *testing.T) {
	extractor := &CursorExtractor{}
	events, maxSeq, err := extractor.Extract(json.RawMessage(syntheticCursorPage))
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if maxSeq != 6 {
		t.Fatalf("maxSeq = %d, want 6", maxSeq)
	}
	// move + click from the action batch, then the screenshot cursor.
	// tool_started, not_run, semantic press without pointer movement,
	// and browser actions must not produce cursor events.
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 cursor events", events)
	}
	want := []struct {
		action string
		x, y   float64
	}{
		{"move", 480, 270},
		{"click", 960, 540},
		{"move", 960, 540},
	}
	for i, w := range want {
		got := events[i]
		if got.Action != w.action || got.X != w.x || got.Y != w.y {
			t.Errorf("events[%d] = %+v, want action=%s x=%v y=%v", i, got, w.action, w.x, w.y)
		}
		if got.Space != "desktop_px" || got.TaskID != "task-synthetic" || got.Type != "cursor" {
			t.Errorf("events[%d] identity = %+v", i, got)
		}
		if got.Frame == nil || got.Frame.Width != 1920 || got.Frame.Height != 1080 {
			t.Errorf("events[%d] frame = %+v, want virtual screen 1920x1080", i, got.Frame)
		}
	}
	if events[1].At != "2026-12-25T06:00:02Z" {
		t.Errorf("click At = %q", events[1].At)
	}
}

func TestCursorExtractorEmptyAndMalformedPages(t *testing.T) {
	extractor := &CursorExtractor{}
	events, maxSeq, err := extractor.Extract(json.RawMessage(`{"task_id":"t","events":[]}`))
	if err != nil || len(events) != 0 || maxSeq != 0 {
		t.Fatalf("empty page = %v, %d, %v", events, maxSeq, err)
	}
	if _, _, err := extractor.Extract(json.RawMessage(`not json`)); err == nil {
		t.Fatal("malformed page error = nil, want decode error")
	}
}

type fakeCursorSource struct {
	messages []any
}

func (f fakeCursorSource) WatchCursor(ctx context.Context, vmID string, emit func(message any)) error {
	emit(CursorStatus{Type: "status", State: "watching"})
	for _, message := range f.messages {
		emit(message)
	}
	<-ctx.Done()
	return nil
}

func TestCursorEventsEndpointStreamsAndRequiresAuth(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	if err := store.Upsert(vm.Record{
		ID: "vm-alpha", Kind: vm.KindMultipass, DisplayName: "vm-alpha",
		DesktopType: "vnc", DesktopHost: "192.0.2.10", DesktopPort: 5901,
		Status: vm.StatusReady, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	srv := New(store, nil)
	srv.SetCursorSource(fakeCursorSource{messages: []any{
		CursorEvent{Type: "cursor", Seq: 4, TaskID: "task-synthetic", Action: "click",
			X: 960, Y: 540, Space: "desktop_px",
			Frame: &CursorFrame{Width: 1920, Height: 1080}, At: "2026-12-25T06:00:02Z"},
	}})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Unauthenticated: same 401 as every dashboard route.
	resp, err := http.Get(ts.URL + "/api/vm-cursor-events?id=vm-alpha")
	if err != nil {
		t.Fatalf("unauthenticated GET error = %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	client := &http.Client{Jar: jar}
	bootstrap, err := client.Get(ts.URL + "/?bootstrap=" + url.QueryEscape(srv.bootstrapToken))
	if err != nil {
		t.Fatalf("bootstrap GET error = %v", err)
	}
	_ = bootstrap.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/vm-cursor-events?id=vm-alpha", nil)
	if err != nil {
		t.Fatalf("NewRequest error = %v", err)
	}
	stream, err := client.Do(req)
	if err != nil {
		t.Fatalf("stream GET error = %v", err)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", stream.StatusCode)
	}
	if ct := stream.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	reader := bufio.NewReader(stream.Body)
	var lines []string
	for len(lines) < 2 {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read stream: %v (lines so far %q)", err, lines)
		}
		if strings.HasPrefix(line, "data: ") {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, "data: ")))
		}
	}
	var status CursorStatus
	if err := json.Unmarshal([]byte(lines[0]), &status); err != nil || status.State != "watching" {
		t.Fatalf("first message = %q, want watching status", lines[0])
	}
	var event CursorEvent
	if err := json.Unmarshal([]byte(lines[1]), &event); err != nil {
		t.Fatalf("decode cursor event: %v", err)
	}
	if event.Action != "click" || event.X != 960 || event.Y != 540 || event.Space != "desktop_px" {
		t.Fatalf("cursor event = %+v", event)
	}

	// Unknown VM is a 404, not an open stream.
	missing, err := client.Get(ts.URL + "/api/vm-cursor-events?id=vm-missing")
	if err != nil {
		t.Fatalf("missing VM GET error = %v", err)
	}
	_ = missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("missing VM status = %d, want 404", missing.StatusCode)
	}
}

func TestCursorEventsEndpointWithoutSourceReportsUnavailable(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	if err := store.Upsert(vm.Record{
		ID: "vm-alpha", Kind: vm.KindMultipass, DisplayName: "vm-alpha",
		Status: vm.StatusReady, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	srv := New(store, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	client := &http.Client{Jar: jar}
	bootstrap, err := client.Get(ts.URL + "/?bootstrap=" + url.QueryEscape(srv.bootstrapToken))
	if err != nil {
		t.Fatalf("bootstrap GET error = %v", err)
	}
	_ = bootstrap.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/vm-cursor-events?id=vm-alpha", nil)
	if err != nil {
		t.Fatalf("NewRequest error = %v", err)
	}
	stream, err := client.Do(req)
	if err != nil {
		t.Fatalf("stream GET error = %v", err)
	}
	defer func() { _ = stream.Body.Close() }()
	line, err := bufio.NewReader(stream.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if !strings.Contains(line, `"state":"unavailable"`) {
		t.Fatalf("first line = %q, want unavailable status", line)
	}
}
