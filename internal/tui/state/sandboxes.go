// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import "time"

// ProvisionSandbox registers a pending sandbox row and delegates creation to the backend.
func (s *Runtime) ProvisionSandbox(name, region, image string) string {
	return s.ProvisionSandboxWithOptions(SandboxCreateRequest{Name: name, Region: region, Image: image})
}

// ProvisionSandboxWithOptions registers a pending sandbox row and delegates creation to the backend.
func (s *Runtime) ProvisionSandboxWithOptions(req SandboxCreateRequest) string {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "sandbox create")
		return ""
	}
	id := "sbx-pending-" + hex4()
	s.enqueue(func() {
		sb := Sandbox{
			ID: id, Name: pickName(req.Name, id),
			Region:  pickValue(req.Region, "local"),
			Image:   pickValue(req.Image, "managed"),
			Gateway: "openshell",
			State:   SandboxProvisioning,
			VCPUs:   8, RAMGi: 16, DiskGi: 80, BridgePort: 8765,
			CreatedAt:    time.Now().UTC(),
			StateEntered: time.Now().UTC(),
		}
		s.sbOps[id] = struct{}{}
		s.snap.Sandboxes = append(s.snap.Sandboxes, sb)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSandboxMgr,
			Msg:    "sandbox create requested from TUI",
			Fields: map[string]string{"sbx": id},
		})
	})
	go s.createSandboxLive(id, req)
	return id
}

func (s *Runtime) EditSandbox(id string, req SandboxEditRequest) {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "sandbox edit")
		return
	}
	s.RunOperation(sandboxEditOperation(id, req))
}

// DestroySandbox marks a sandbox as destroying and delegates deletion to the backend.
func (s *Runtime) DestroySandbox(id string) {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "sandbox destroy")
		return
	}
	s.enqueue(func() {
		s.sbOps[id] = struct{}{}
		for i := range s.snap.Sandboxes {
			if s.snap.Sandboxes[i].ID == id {
				s.snap.Sandboxes[i].State = SandboxDestroying
				s.snap.Sandboxes[i].StateEntered = time.Now().UTC()
				break
			}
		}
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogWarn, Source: SourceSandboxMgr,
			Msg: "sandbox destroy requested from TUI", Fields: map[string]string{"sbx": id},
		})
	})
	go s.destroySandboxLive(id)
}

// FetchSandboxLog tails the selected sandbox log through the CLI and records
// the returned lines in the contextual TUI log stream.
func (s *Runtime) FetchSandboxLog(id string) {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "sandbox log")
		return
	}
	s.RunOperation(sandboxLogOperation(id, 80))
}

func (s *Runtime) createSandboxLive(pendingID string, req SandboxCreateRequest) {
	ctx := s.lifecycleContext()
	op := sandboxCreateOperation(req)
	op.Fields = map[string]string{"sbx": pendingID}
	result, err := s.runOperation(ctx, op)
	if err != nil {
		s.failSandbox(pendingID, err)
		return
	}
	var resp operationSandboxCreateResponse
	if err := decodeOperationJSON(result, &resp, op); err != nil {
		s.failSandbox(pendingID, err)
		return
	}
	createResult := sandboxCreateResultFromOperation(resp.Sandbox, req)

	s.enqueueCritical(func() {
		delete(s.sbOps, pendingID)
		sb := sandboxFromResult(pendingID, req, createResult)
		s.remapSandboxLogsLocked(pendingID, sb.ID)
		s.resolvePendingSandboxLinkLocked(pendingID, sb.ID)
		replaced := false
		out := s.snap.Sandboxes[:0]
		for _, current := range s.snap.Sandboxes {
			if current.ID == pendingID || current.ID == sb.ID {
				if !replaced {
					out = append(out, sb)
					replaced = true
				}
				continue
			}
			out = append(out, current)
		}
		if replaced {
			s.snap.Sandboxes = out
		} else {
			s.snap.Sandboxes = append(out, sb)
		}
		s.snap.DefaultSbx = sb.ID
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSandboxMgr,
			Msg:    "sandbox created from TUI",
			Fields: map[string]string{"sbx": sb.ID},
		})
	})
	s.refreshOnce(ctx)
}

func (s *Runtime) destroySandboxLive(id string) {
	ctx := s.lifecycleContext()
	op := sandboxDestroyOperation(id)
	_, err := s.runOperation(ctx, op)
	if err != nil {
		s.failSandbox(id, err)
		return
	}

	s.enqueueCritical(func() {
		delete(s.sbOps, id)
		out := s.snap.Sandboxes[:0]
		for _, sb := range s.snap.Sandboxes {
			if sb.ID != id {
				out = append(out, sb)
			}
		}
		s.snap.Sandboxes = out
		if s.snap.DefaultSbx == id {
			s.snap.DefaultSbx = ""
			if len(s.snap.Sandboxes) > 0 {
				s.snap.DefaultSbx = s.snap.Sandboxes[0].ID
			}
		}
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSandboxMgr,
			Msg:    "sandbox destroyed from TUI",
			Fields: map[string]string{"sbx": id},
		})
	})
	s.refreshOnce(ctx)
}

func (s *Runtime) remapSandboxLogsLocked(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	for i := range s.snap.Logs {
		line := &s.snap.Logs[i]
		if line.Source != SourceSandboxMgr || line.Fields["sbx"] != from {
			continue
		}
		if line.Fields == nil {
			line.Fields = map[string]string{}
		}
		line.Fields["pending_sbx"] = from
		line.Fields["sbx"] = to
	}
}

func (s *Runtime) failSandbox(id string, err error) {
	summary := summarizeLifecycleError(err)
	s.enqueueCritical(func() {
		delete(s.sbOps, id)
		s.dropPendingLinksLocked(id)
		found := false
		for i := range s.snap.Sandboxes {
			if s.snap.Sandboxes[i].ID == id {
				s.snap.Sandboxes[i].State = SandboxFailed
				s.snap.Sandboxes[i].LastError = summary
				s.snap.Sandboxes[i].StateEntered = time.Now().UTC()
				found = true
				break
			}
		}
		if !found {
			now := time.Now().UTC()
			s.snap.Sandboxes = append(s.snap.Sandboxes, Sandbox{
				ID:           id,
				Name:         id,
				Region:       "local",
				Image:        "managed",
				Gateway:      "openshell",
				State:        SandboxFailed,
				LastError:    summary,
				CreatedAt:    now,
				StateEntered: now,
			})
		}
		s.normalizeDefaultSandboxLocked()
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogError, Source: SourceSandboxMgr,
			Msg:    "sandbox operation failed: " + summary,
			Fields: map[string]string{"sbx": id},
		})
	})
}

func sandboxFromResult(pendingID string, req SandboxCreateRequest, result SandboxCreateResult) Sandbox {
	now := time.Now().UTC()
	createdAt := result.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	id := firstNonEmpty(result.ID, pendingID)
	state := result.State
	if state == "" {
		state = SandboxReady
	}
	return Sandbox{
		ID: id, Name: firstNonEmpty(result.Name, req.Name, id),
		Region:       pickValue(firstNonEmpty(result.Region, req.Region), "local"),
		Image:        pickValue(firstNonEmpty(result.Image, req.Image), "managed"),
		Gateway:      pickValue(result.Gateway, "openshell"),
		State:        state,
		AgentVersion: result.OpenShellVersion,
		VCPUs:        8, RAMGi: 16, DiskGi: 80, BridgePort: 8765,
		CreatedAt:    createdAt,
		StateEntered: now,
	}
}
