// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// CursorFrame is a desktop-pixel rectangle a cursor point can be
// normalized against: the virtual screen bounds when the agent has
// observed them, otherwise the capture bounds of the state the action
// ran against.
type CursorFrame struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// CursorEvent is one real agent pointer position, extracted from a
// persisted task event. X and Y are absolute desktop pixels
// (space "desktop_px"); the page maps them onto the VNC framebuffer,
// falling back to Frame when the point is outside the framebuffer.
type CursorEvent struct {
	Type   string       `json:"type"` // always "cursor"
	Seq    int          `json:"seq"`
	TaskID string       `json:"taskId,omitempty"`
	Action string       `json:"action"` // click, press, move, drag or scroll
	X      float64      `json:"x"`
	Y      float64      `json:"y"`
	Space  string       `json:"space"` // always "desktop_px"
	Frame  *CursorFrame `json:"frame,omitempty"`
	At     string       `json:"at,omitempty"`
}

// CursorStatus reports whether cursor events can flow for a VM, so the
// page (and tests) can tell "no source wired" apart from "agent idle".
type CursorStatus struct {
	Type   string `json:"type"`  // always "status"
	State  string `json:"state"` // unavailable, waiting, watching or error
	Detail string `json:"detail,omitempty"`
}

// CursorSource streams real cursor events for one VM until ctx ends.
// emit receives CursorEvent and CursorStatus values. Implementations
// must never invent motion: no event means the agent did not act.
type CursorSource interface {
	WatchCursor(ctx context.Context, vmID string, emit func(message any)) error
}

// SetCursorSource wires the task-event source behind
// /api/vm-cursor-events. Without one the endpoint still answers,
// reporting state "unavailable" and streaming no cursor events.
func (s *Server) SetCursorSource(source CursorSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursorSource = source
}

func (s *Server) getCursorSource() CursorSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursorSource
}

// handleVMCursorEvents serves Server-Sent Events for one VM. It is
// behind the same session authorization as every dashboard route.
func (s *Server) handleVMCursorEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "vm id is required", http.StatusBadRequest)
		return
	}
	// Existence only, from the registry list: Get would also resolve
	// credentials, and a record whose credentials still need migration
	// is a registered VM, not a 404. The cursor stream carries no
	// secret, so it must not fail on credential state.
	found, err := vmRegistered(s.store, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "vm not found", http.StatusNotFound)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	messages := make(chan any, 32)
	source := s.getCursorSource()
	if source == nil {
		messages <- CursorStatus{Type: "status", State: "unavailable", Detail: "no cursor event source is wired"}
	} else {
		go func() {
			emit := func(message any) {
				select {
				case messages <- message:
				case <-ctx.Done():
				}
			}
			if err := source.WatchCursor(ctx, id, emit); err != nil && ctx.Err() == nil {
				emit(CursorStatus{Type: "status", State: "error", Detail: err.Error()})
			}
		}()
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case message := <-messages:
			payload, err := json.Marshal(message)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// CursorExtractor turns persisted agent task events (the JSON envelope
// harnesscli.EventsAfter returns) into cursor events. It is stateful
// only in remembering the virtual screen bounds once the agent
// observes them, so later points can carry a normalization frame.
//
// The source of truth is the controller's own execution record, not
// the model's requested target: audit "tool_finished" events for
// computer_action carry per-action execution.desktop_coordinates, and
// computer screenshots carry cursor.cursor_position_desktop_px. That
// keeps the overlay honest when a target was a semantic ref, when
// capture_px was a scaled grid, or when an action never dispatched.
type CursorExtractor struct {
	virtualFrame *CursorFrame
}

type taskEventEnvelope struct {
	TaskID string `json:"task_id"`
	Events []struct {
		Seq  int            `json:"seq"`
		Kind string         `json:"kind"`
		Data map[string]any `json:"data"`
	} `json:"events"`
}

// Extract returns the cursor events in one task-event page and the
// highest event sequence seen (0 when the page is empty), so callers
// can advance their polling cursor even over pages with no pointer
// activity.
func (e *CursorExtractor) Extract(raw json.RawMessage) ([]CursorEvent, int, error) {
	var envelope taskEventEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, 0, fmt.Errorf("decode task events: %w", err)
	}
	var out []CursorEvent
	maxSeq := 0
	for _, event := range envelope.Events {
		if event.Seq > maxSeq {
			maxSeq = event.Seq
		}
		out = append(out, e.extractEvent(envelope.TaskID, event.Seq, event.Kind, event.Data)...)
	}
	return out, maxSeq, nil
}

func (e *CursorExtractor) extractEvent(taskID string, seq int, kind string, data map[string]any) []CursorEvent {
	if kind != "audit" || data == nil {
		return nil
	}
	if stringField(data, "event") != "tool_finished" {
		return nil
	}
	tool := stringField(data, "tool")
	if tool != "computer_action" && tool != "computer" {
		return nil
	}
	result := mapField(data, "result")
	// The optional screenshot parser wraps the original envelope.
	if _, hasData := result["data"]; !hasData {
		if observation := mapField(result, "observation"); observation != nil {
			result = observation
		}
	}
	payload := mapField(result, "data")
	if payload == nil {
		return nil
	}
	at := stringField(data, "timestamp")

	if tool == "computer" {
		if frame := frameField(payload, "virtual_screen_bounds_desktop_px"); frame != nil {
			e.virtualFrame = frame
			return nil
		}
		state := mapField(payload, "state")
		cursor := mapField(state, "cursor")
		point := mapField(cursor, "cursor_position_desktop_px")
		x, xOK := numberField(point, "x")
		y, yOK := numberField(point, "y")
		if !xOK || !yOK {
			return nil
		}
		return []CursorEvent{{
			Type: "cursor", Seq: seq, TaskID: taskID, Action: "move",
			X: x, Y: y, Space: "desktop_px",
			Frame: e.frameOr(captureFrame(state)), At: at,
		}}
	}

	results, _ := payload["results"].([]any)
	finalFrame := captureFrame(mapField(mapField(payload, "final_successor"), "visual"))
	var out []CursorEvent
	for _, item := range results {
		result, _ := item.(map[string]any)
		if result == nil {
			continue
		}
		if dispatched, ok := result["dispatched"].(bool); !ok || !dispatched {
			continue
		}
		execution := mapField(result, "execution")
		if stringField(execution, "status") == "not_run" {
			continue
		}
		if moved, ok := execution["system_pointer_moved"].(bool); ok && !moved {
			continue
		}
		point := mapField(execution, "desktop_coordinates")
		x, xOK := numberField(point, "x")
		y, yOK := numberField(point, "y")
		if !xOK || !yOK {
			continue
		}
		action, ok := cursorAction(stringField(result, "action"), execution)
		if !ok {
			continue
		}
		frame := captureFrame(mapField(mapField(result, "successor"), "visual"))
		if frame == nil {
			frame = finalFrame
		}
		out = append(out, CursorEvent{
			Type: "cursor", Seq: seq, TaskID: taskID, Action: action,
			X: x, Y: y, Space: "desktop_px",
			Frame: e.frameOr(frame), At: at,
		})
	}
	return out
}

// cursorAction maps a controller action name to an overlay action.
// Semantic actions only count when the controller confirms the system
// pointer actually moved; otherwise there is no cursor to show.
func cursorAction(action string, execution map[string]any) (string, bool) {
	switch action {
	case "click":
		return "click", true
	case "mouse_down":
		return "press", true
	case "move_pointer", "mouse_up":
		return "move", true
	case "drag":
		return "drag", true
	case "scroll", "scroll_delta":
		return "scroll", true
	case "press", "invoke", "focus", "select", "expand", "collapse":
		if moved, ok := execution["system_pointer_moved"].(bool); ok && moved {
			return "click", true
		}
	}
	return "", false
}

func (e *CursorExtractor) frameOr(fallback *CursorFrame) *CursorFrame {
	if e.virtualFrame != nil {
		return e.virtualFrame
	}
	return fallback
}

// captureFrame reads geometry.capture_bounds_desktop_px from a visual
// state or successor payload.
func captureFrame(visual map[string]any) *CursorFrame {
	return frameField(mapField(visual, "geometry"), "capture_bounds_desktop_px")
}

func frameField(parent map[string]any, key string) *CursorFrame {
	rect := mapField(parent, key)
	x, xOK := numberField(rect, "x")
	y, yOK := numberField(rect, "y")
	width, widthOK := numberField(rect, "width")
	height, heightOK := numberField(rect, "height")
	if !xOK || !yOK || !widthOK || !heightOK || width <= 0 || height <= 0 {
		return nil
	}
	return &CursorFrame{X: x, Y: y, Width: width, Height: height}
}

func mapField(parent map[string]any, key string) map[string]any {
	if parent == nil {
		return nil
	}
	value, _ := parent[key].(map[string]any)
	return value
}

func stringField(parent map[string]any, key string) string {
	if parent == nil {
		return ""
	}
	value, _ := parent[key].(string)
	return value
}

func numberField(parent map[string]any, key string) (float64, bool) {
	if parent == nil {
		return 0, false
	}
	value, ok := parent[key].(float64)
	return value, ok
}
