// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package logview

import (
	"reflect"
	"testing"
)

func TestFilterContainerLinesIsCaseInsensitive(t *testing.T) {
	lines := []string{
		"GPU Ready",
		"workflow started",
		"terminal attached",
	}

	got := FilterContainerLines(lines, "gpu")
	want := []string{"GPU Ready"}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FilterContainerLines() = %#v, want %#v", got, want)
	}
}

func TestFilterContainerLinesTrimsQueryWhitespace(t *testing.T) {
	lines := []string{"GPU Ready", "workflow started"}

	got := FilterContainerLines(lines, "  gpu  ")
	want := []string{"GPU Ready"}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FilterContainerLines() = %#v, want %#v", got, want)
	}
}

func TestFilterExecutionEventsMatchesVisibleFields(t *testing.T) {
	events := []ExecutionEvent{
		{
			Type:      "log",
			Timestamp: "2026-04-07T12:00:00Z",
			Level:     "INFO",
			Message:   "workflow started",
			Source:    "workflow",
			Agent:     "default",
			RawType:   "workflow_start",
		},
		{
			Type:      "log",
			Timestamp: "2026-04-07T12:00:01Z",
			Level:     "INFO",
			Message:   "tool ran",
			Source:    "terminal_use",
			Agent:     "terminal_use",
			RawType:   "tool_output",
		},
	}

	got := FilterExecutionEvents(events, "INFO workflow")
	if len(got) != 1 {
		t.Fatalf("len(FilterExecutionEvents()) = %d, want 1", len(got))
	}

	if got[0].Message != "workflow started" {
		t.Fatalf("FilterExecutionEvents()[0].Message = %q, want %q", got[0].Message, "workflow started")
	}
}

func TestFilterExecutionEventsTrimsQueryWhitespace(t *testing.T) {
	events := []ExecutionEvent{
		{
			Timestamp: "2026-04-07T12:00:00Z",
			Level:     "INFO",
			Message:   "workflow started",
			Source:    "workflow",
			Agent:     "default",
			RawType:   "workflow_start",
		},
	}

	got := FilterExecutionEvents(events, "  INFO workflow  ")
	if len(got) != 1 {
		t.Fatalf("len(FilterExecutionEvents()) = %d, want 1", len(got))
	}
}

func TestFilterExecutionEventsMatchesRenderedRowSubstring(t *testing.T) {
	events := []ExecutionEvent{
		{
			Timestamp: "2026-04-07T12:00:00Z",
			Level:     "INFO",
			Message:   "workflow started",
			Source:    "workflow",
			Agent:     "default",
			RawType:   "workflow_start",
		},
		{
			Timestamp: "2026-04-07T12:00:01Z",
			Level:     "INFO",
			Message:   "tool ran",
			Source:    "terminal_use",
			Agent:     "terminal_use",
			RawType:   "tool_output",
		},
	}

	got := FilterExecutionEvents(events, "2026-04-07T12:00:00Z INFO")
	if len(got) != 1 {
		t.Fatalf("len(FilterExecutionEvents()) = %d, want 1", len(got))
	}

	if got[0].Message != "workflow started" {
		t.Fatalf("FilterExecutionEvents()[0].Message = %q, want %q", got[0].Message, "workflow started")
	}
}

func TestFilterHelpersReturnFullInputWhenQueryIsEmpty(t *testing.T) {
	lines := []string{"one", "two"}
	events := []ExecutionEvent{{Message: "hello"}, {Message: "world"}}

	if got := FilterContainerLines(lines, ""); !reflect.DeepEqual(got, lines) || &got[0] == &lines[0] {
		t.Fatalf("FilterContainerLines() = %#v, want copy of %#v", got, lines)
	}

	if got := FilterExecutionEvents(events, ""); !reflect.DeepEqual(got, events) || &got[0] == &events[0] {
		t.Fatalf("FilterExecutionEvents() = %#v, want copy of %#v", got, events)
	}

	emptyLines := make([]string, 0)
	filteredLines := FilterContainerLines(emptyLines, "")
	if filteredLines == nil {
		t.Fatalf("FilterContainerLines(empty, \"\") returned nil, want empty non-nil slice")
	}
	if len(filteredLines) != 0 {
		t.Fatalf("FilterContainerLines(empty, \"\") len = %d, want 0", len(filteredLines))
	}

	emptyEvents := make([]ExecutionEvent, 0)
	filteredEvents := FilterExecutionEvents(emptyEvents, "")
	if filteredEvents == nil {
		t.Fatalf("FilterExecutionEvents(empty, \"\") returned nil, want empty non-nil slice")
	}
	if len(filteredEvents) != 0 {
		t.Fatalf("FilterExecutionEvents(empty, \"\") len = %d, want 0", len(filteredEvents))
	}

	if got := FilterContainerLines(lines, "   "); !reflect.DeepEqual(got, lines) {
		t.Fatalf("FilterContainerLines(all-space) = %#v, want %#v", got, lines)
	}

	if got := FilterExecutionEvents(events, "   "); !reflect.DeepEqual(got, events) {
		t.Fatalf("FilterExecutionEvents(all-space) = %#v, want %#v", got, events)
	}
}
