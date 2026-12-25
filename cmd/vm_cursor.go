// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"ansy/oca/internal/config"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/vmdashboard"
)

// vmCursorSource feeds the dashboard's agent-cursor overlay with real
// pointer events from the task running against a VM:
//
//	VM -> linked sandbox (sandbox registry) -> active task
//	   -> persisted task events (harnesscli EventsAfter)
//	   -> vmdashboard.CursorExtractor -> SSE -> overlay
//
// It polls because task events live in the sandbox's SQLite store and
// the existing read path is an exec into the sandbox; there is no
// push channel to subscribe to. Polling only runs while a dashboard
// page holds the SSE stream open. Nothing is synthesized: when no
// sandbox is linked, no task is active, or the agent has not acted,
// the overlay simply receives no cursor events.
type vmCursorSource struct {
	listSandboxes func() ([]sandbox.Record, error)
	newClient     func(record sandbox.Record) (cursorEventClient, error)
	pollInterval  time.Duration
	errorBackoff  time.Duration
	now           func() time.Time

	mu      sync.Mutex
	clients map[string]cursorEventClient
	// Last polled sequence per sandbox+task, kept across SSE
	// reconnects so a reopened page does not replay task history.
	sequences map[string]int
}

type cursorEventClient interface {
	EventsAfter(ctx context.Context, target, taskID string, after, limit int, runsDir string) (json.RawMessage, error)
}

func newVMCursorSource() *vmCursorSource {
	return &vmCursorSource{
		listSandboxes: func() ([]sandbox.Record, error) {
			return sandbox.NewStore(config.SandboxesPath()).ListSandboxes()
		},
		newClient: func(record sandbox.Record) (cursorEventClient, error) {
			return newHarnessClientForRecord(record)
		},
		pollInterval: time.Second,
		errorBackoff: 5 * time.Second,
		now:          time.Now,
		clients:      make(map[string]cursorEventClient),
		sequences:    make(map[string]int),
	}
}

func (s *vmCursorSource) WatchCursor(ctx context.Context, vmID string, emit func(message any)) error {
	extractor := &vmdashboard.CursorExtractor{}
	var (
		taskKey  string // sandboxID + taskID currently being followed
		after    int
		primed   bool // history up to `after` has been seen; replay is suppressed
		reprime  bool // a waiting gap happened; next page is history again
		lastStat string
	)
	status := func(state, detail string) {
		if state == lastStat {
			return
		}
		lastStat = state
		emit(vmdashboard.CursorStatus{Type: "status", State: state, Detail: detail})
	}

	for {
		wait := s.pollInterval
		record, taskID, found := s.linkedActiveTask(vmID)
		if !found {
			status("waiting", "no linked sandbox with an active task for this vm")
			taskKey, primed, reprime = "", false, true
		} else {
			key := record.ID + "\x00" + taskID
			if key != taskKey {
				taskKey = key
				after, primed = s.rememberedSequence(key)
				if reprime {
					// Events from the gap are history, not live
					// motion, even for a previously followed task.
					primed, reprime = false, false
				}
			}
			client, err := s.clientFor(record)
			if err == nil {
				var raw json.RawMessage
				raw, err = client.EventsAfter(ctx, record.ID, taskID, after, 0, record.ActiveTaskRunsDir)
				if err == nil {
					var events []vmdashboard.CursorEvent
					var maxSeq int
					events, maxSeq, err = extractor.Extract(raw)
					if err == nil {
						if maxSeq > after {
							after = maxSeq
							s.rememberSequence(key, after)
						}
						status("watching", "")
						for _, event := range events {
							// The first page after connecting is task
							// history, not live motion. Only a point
							// fresh enough to still be on screen is
							// shown; the rest just primes the cursor.
							if !primed && !s.fresh(event.At) {
								continue
							}
							emit(event)
						}
						primed = true
					}
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				status("error", err.Error())
				wait = s.errorBackoff
			}
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

// linkedActiveTask finds the sandbox linked to vmID and its active
// task, re-reading the registry each poll so linking a sandbox or
// starting a task while the dashboard is open starts the stream.
func (s *vmCursorSource) linkedActiveTask(vmID string) (sandbox.Record, string, bool) {
	records, err := s.listSandboxes()
	if err != nil {
		return sandbox.Record{}, "", false
	}
	for _, record := range records {
		if record.LinkedVM != vmID {
			continue
		}
		if taskID := strings.TrimSpace(record.ActiveTaskID); taskID != "" {
			return record, taskID, true
		}
		return record, "", false
	}
	return sandbox.Record{}, "", false
}

func (s *vmCursorSource) clientFor(record sandbox.Record) (cursorEventClient, error) {
	// Key on the binding fields too: a relinked or recreated sandbox
	// with the same ID must not reuse a client built for the old one.
	key := strings.Join([]string{
		record.ID, record.AgentRuntime, record.LinkedVM,
		record.GatewayName, record.Workspace, record.OpenShellObjectID,
	}, "\x00")
	s.mu.Lock()
	defer s.mu.Unlock()
	if client, ok := s.clients[key]; ok {
		return client, nil
	}
	client, err := s.newClient(record)
	if err != nil {
		return nil, err
	}
	s.clients[key] = client
	return client, nil
}

func (s *vmCursorSource) rememberedSequence(key string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	after, ok := s.sequences[key]
	return after, ok
}

func (s *vmCursorSource) rememberSequence(key string, after int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sequences[key] = after
}

// fresh reports whether an event timestamp is inside the overlay's
// own 4s visibility window, so a just-acted point can show on connect
// without replaying older history as if it were live.
func (s *vmCursorSource) fresh(at string) bool {
	if at == "" {
		return false
	}
	when, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return false
	}
	age := s.now().Sub(when)
	return age >= -time.Second && age <= 4*time.Second
}
