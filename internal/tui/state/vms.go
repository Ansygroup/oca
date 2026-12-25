// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// AddBYOVM adds a new BYOVM target in agent-installing state.
func (s *Runtime) AddBYOVM(req VMAddRequest) string {
	if s.backend == nil {
		s.backendUnavailable(SourceSSH, "vm add")
		return ""
	}
	id := "byovm-pending-" + hex4()
	port := req.Port
	if port == 0 {
		port = 22
	}
	s.enqueue(func() {
		b := BYOVM{
			ID: id, Name: pickName(req.Name, id),
			Host: pickValue(req.Host, "pending"), Port: port, User: pickValue(req.User, "ubuntu"),
			SSH:          SSHUnknown,
			Agent:        AgentInstalling,
			Caps:         []string{"computer_use", "browser_use", "terminal_use"},
			LastSeen:     time.Now().UTC(),
			StateEntered: time.Now().UTC(),
		}
		s.vmOps[id] = struct{}{}
		s.snap.BYOVMs = append(s.snap.BYOVMs, b)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSSH,
			Msg:    "vm add requested from TUI",
			Fields: map[string]string{"vm": id, "host": b.Host},
		})
	})
	go s.addVMLive(id, req)
	return id
}

// CreateVM starts local VM creation via the backend.
func (s *Runtime) CreateVM(req VMCreateRequest) string {
	if s.backend == nil {
		s.backendUnavailable(SourceSSH, "vm create")
		return ""
	}
	id := strings.TrimSpace(req.Name)
	if id == "" {
		id = "vm-pending-" + hex4()
	}
	s.enqueue(func() {
		now := time.Now().UTC()
		s.vmOps[id] = struct{}{}
		b := BYOVM{
			ID: id, Name: id,
			Host: "creating", Port: 22, User: "ubuntu",
			SSH:          SSHUnknown,
			Agent:        AgentInstalling,
			Caps:         []string{"computer_use", "browser_use", "terminal_use"},
			LastSeen:     now,
			StateEntered: now,
		}
		s.snap.BYOVMs = append(s.snap.BYOVMs, b)
		s.appendLogLocked(LogLine{
			Time: now, Level: LogInfo, Source: SourceSSH,
			Msg:    "vm create requested from TUI",
			Fields: map[string]string{"vm": id, "image": req.Image, "cpus": strconv.Itoa(req.CPUs), "memory": req.Memory, "disk": req.Disk},
		})
	})
	go s.createVMLive(id, req)
	return id
}

// TestBYOVM validates a BYOVM target via the backend.
func (s *Runtime) TestBYOVM(id string) {
	if s.backend == nil {
		s.backendUnavailable(SourceSSH, "vm test")
		return
	}
	s.enqueue(func() {
		for i := range s.snap.BYOVMs {
			if s.snap.BYOVMs[i].ID == id {
				s.snap.BYOVMs[i].SSH = SSHTesting
				s.snap.BYOVMs[i].LastError = ""
				s.snap.BYOVMs[i].StateEntered = time.Now().UTC()
				s.appendLogLocked(LogLine{
					Time: time.Now().UTC(), Level: LogInfo, Source: SourceSSH,
					Msg:    "vm test requested from TUI",
					Fields: map[string]string{"vm": id, "host": s.snap.BYOVMs[i].Host},
				})
				return
			}
		}
	})
	go s.testVMLive(id)
}

// DownVM tears down a registered VM target. In live mode this delegates to
// vm destroy so Multipass instances are deleted before registry cleanup.
func (s *Runtime) DownVM(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	if s.backend == nil {
		s.backendUnavailable(SourceSSH, "vm destroy")
		return
	}
	s.enqueue(func() {
		now := time.Now().UTC()
		s.vmOps[id] = struct{}{}
		for i := range s.snap.BYOVMs {
			if s.snap.BYOVMs[i].ID == id {
				s.snap.BYOVMs[i].SSH = SSHDown
				s.snap.BYOVMs[i].Agent = AgentRemoving
				s.snap.BYOVMs[i].LastError = ""
				s.snap.BYOVMs[i].StateEntered = now
				break
			}
		}
		s.appendLogLocked(LogLine{
			Time: now, Level: LogWarn, Source: SourceSSH,
			Msg:    "vm destroy requested from TUI",
			Fields: map[string]string{"vm": id},
		})
	})
	go s.downVMLive(id)
}

// ListVMs runs the public vm list CLI command and refreshes the live snapshot.
func (s *Runtime) ListVMs() {
	s.RunOperation(vmListOperation())
}

// RemoveVM removes a VM from the local registry without deleting the machine.
func (s *Runtime) RemoveVM(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	s.RunOperation(vmRemoveOperation(id))
}

// DismissVM drops a local pending/failed VM row that never reached the registry.
func (s *Runtime) DismissVM(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	s.enqueueCritical(func() {
		delete(s.vmOps, id)
		s.dropPendingLinksLocked(id)
		out := s.snap.BYOVMs[:0]
		for _, vm := range s.snap.BYOVMs {
			if vm.ID != id {
				out = append(out, vm)
			}
		}
		s.snap.BYOVMs = out
		s.removeBindingsForVMLocked(id)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSSH,
			Msg:    "vm pending row dismissed from TUI",
			Fields: map[string]string{"vm": id},
		})
	})
}

// OpenVMDashboard starts the CLI-backed desktop dashboard command.
func (s *Runtime) OpenVMDashboard() {
	s.RunOperation(vmDashboardOperation())
}

func (s *Runtime) createVMLive(pendingID string, req VMCreateRequest) {
	ctx := s.lifecycleContext()
	op := vmCreateOperation(req)
	op.Fields = map[string]string{"vm": pendingID}
	result, err := s.runOperation(ctx, op)
	if err != nil {
		s.failVM(pendingID, err)
		return
	}
	var resp operationVMActionResponse
	if err := decodeOperationJSON(result, &resp, op); err != nil {
		s.failVM(pendingID, err)
		return
	}
	s.replaceVM(pendingID, vmResultFromOperation(resp.VM), "vm created from TUI")
	s.refreshOnce(ctx)
}

func (s *Runtime) addVMLive(pendingID string, req VMAddRequest) {
	ctx := s.lifecycleContext()
	op, err := vmAddOperation(req)
	if err == nil {
		op.Fields = map[string]string{"vm": pendingID, "host": req.Host}
	}
	var result OperationResult
	if err == nil {
		result, err = s.runOperation(ctx, op)
	}
	if err != nil {
		s.failVM(pendingID, err)
		return
	}
	var resp operationVMActionResponse
	if err := decodeOperationJSON(result, &resp, op); err != nil {
		s.failVM(pendingID, err)
		return
	}
	s.replaceVM(pendingID, vmResultFromOperation(resp.VM), "vm registered from TUI")
	s.refreshOnce(ctx)
}

func (s *Runtime) testVMLive(id string) {
	ctx := s.lifecycleContext()
	op := vmTestOperation(id)
	result, err := s.runOperation(ctx, op)
	if err == nil {
		var resp operationVMTestResponse
		if decodeErr := decodeOperationJSON(result, &resp, op); decodeErr != nil {
			err = decodeErr
		} else if !resp.OK {
			err = errors.New(firstNonEmpty(resp.Error, "vm test failed"))
		}
	}
	s.enqueueCritical(func() {
		for i := range s.snap.BYOVMs {
			if s.snap.BYOVMs[i].ID != id {
				continue
			}
			if err != nil {
				s.snap.BYOVMs[i].SSH = SSHDown
				s.snap.BYOVMs[i].Agent = AgentFailed
				s.snap.BYOVMs[i].LastError = summarizeLifecycleError(err)
				s.snap.BYOVMs[i].StateEntered = time.Now().UTC()
				s.appendLogLocked(LogLine{
					Time: time.Now().UTC(), Level: LogError, Source: SourceSSH,
					Msg:    "vm test failed: " + s.snap.BYOVMs[i].LastError,
					Fields: map[string]string{"vm": id},
				})
				return
			}
			s.snap.BYOVMs[i].SSH = SSHUp
			s.snap.BYOVMs[i].Agent = AgentInstalled
			s.snap.BYOVMs[i].LastError = ""
			s.snap.BYOVMs[i].LastSeen = time.Now().UTC()
			s.snap.BYOVMs[i].StateEntered = time.Now().UTC()
			s.appendLogLocked(LogLine{
				Time: time.Now().UTC(), Level: LogInfo, Source: SourceSSH,
				Msg:    "vm test succeeded",
				Fields: map[string]string{"vm": id},
			})
			return
		}
	})
}

func (s *Runtime) downVMLive(id string) {
	ctx := s.lifecycleContext()
	op := vmDownOperation(id)
	_, err := s.runOperation(ctx, op)
	if err != nil {
		s.failVM(id, err)
		return
	}

	s.enqueueCritical(func() {
		delete(s.vmOps, id)
		out := s.snap.BYOVMs[:0]
		for _, vm := range s.snap.BYOVMs {
			if vm.ID != id {
				out = append(out, vm)
			}
		}
		s.snap.BYOVMs = out
		s.removeBindingsForVMLocked(id)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSSH,
			Msg:    "vm destroy completed from TUI",
			Fields: map[string]string{"vm": id},
		})
	})
	s.refreshOnce(ctx)
}

func (s *Runtime) replaceVM(pendingID string, result VMResult, msg string) {
	s.enqueueCritical(func() {
		delete(s.vmOps, pendingID)
		vm := byovmFromResult(result)
		replaced := false
		for i := range s.snap.BYOVMs {
			if s.snap.BYOVMs[i].ID == pendingID {
				s.snap.BYOVMs[i] = vm
				replaced = true
				break
			}
		}
		if !replaced {
			s.snap.BYOVMs = append(s.snap.BYOVMs, vm)
		}
		s.resolvePendingVMLinkLocked(pendingID, vm.ID)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSSH,
			Msg:    msg,
			Fields: map[string]string{"vm": vm.ID, "host": vm.Host},
		})
	})
}

func (s *Runtime) failVM(id string, err error) {
	summary := summarizeLifecycleError(err)
	s.enqueueCritical(func() {
		delete(s.vmOps, id)
		s.dropPendingLinksLocked(id)
		for i := range s.snap.BYOVMs {
			if s.snap.BYOVMs[i].ID == id {
				s.snap.BYOVMs[i].SSH = SSHDown
				s.snap.BYOVMs[i].Agent = AgentFailed
				s.snap.BYOVMs[i].LastError = summary
				s.snap.BYOVMs[i].StateEntered = time.Now().UTC()
				break
			}
		}
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogError, Source: SourceSSH,
			Msg:    "vm operation failed: " + summary,
			Fields: map[string]string{"vm": id},
		})
	})
}

func byovmFromResult(result VMResult) BYOVM {
	now := time.Now().UTC()
	updatedAt := result.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	id := firstNonEmpty(result.ID, result.Name)
	port := result.Port
	if port == 0 {
		port = 22
	}
	ssh := SSHUnknown
	agent := AgentInstalling
	switch strings.ToLower(result.Status) {
	case "ready", "":
		ssh = SSHUp
		agent = AgentInstalled
	case "stopped", "unreachable":
		ssh = SSHDown
		agent = AgentFailed
	}
	return BYOVM{
		ID: id, Name: firstNonEmpty(result.Name, id),
		Host: pickValue(result.Host, "unknown"), Port: port, User: pickValue(result.User, "ubuntu"),
		KeyPath:      "(password auth)",
		SSH:          ssh,
		Agent:        agent,
		Caps:         []string{"computer_use", "browser_use", "terminal_use"},
		LastSeen:     updatedAt,
		StateEntered: now,
	}
}
