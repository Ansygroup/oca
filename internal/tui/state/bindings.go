// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"strings"
	"time"
)

func (s *Runtime) bindVMLive(sandboxID, vmID string, role BindingRole) {
	ctx := s.lifecycleContext()
	op := sandboxLinkOperation(sandboxID, vmID, role)
	_, err := s.runOperation(ctx, op)
	if err != nil {
		s.failBinding(sandboxID, vmID, role, err)
		s.refreshOnce(ctx)
		return
	}
	s.refreshOnce(ctx)
}

func (s *Runtime) unbindVMLive(sandboxID, vmID string, role BindingRole) {
	ctx := s.lifecycleContext()
	op := sandboxUnlinkOperation(sandboxID, vmID, role)
	_, err := s.runOperation(ctx, op)
	if err != nil {
		s.appendLogAsync(LogError, SourceSandboxMgr, "unlink failed: "+summarizeLifecycleError(err), map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role)})
		s.refreshOnce(ctx)
		return
	}
	s.refreshOnce(ctx)
}

func (s *Runtime) failBinding(sandboxID, vmID string, role BindingRole, err error) {
	summary := summarizeLifecycleError(err)
	s.enqueueCritical(func() {
		matched := false
		for i := range s.snap.Bindings {
			if s.snap.Bindings[i].SandboxID == sandboxID && s.snap.Bindings[i].VMID == vmID {
				s.snap.Bindings[i].Status = BindingError
				matched = true
			}
		}
		if !matched {
			s.snap.Bindings = append(s.snap.Bindings, Binding{
				SandboxID: sandboxID,
				VMID:      vmID,
				Role:      role,
				Since:     time.Now().UTC(),
				Status:    BindingError,
			})
		}
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogError, Source: SourceSandboxMgr,
			Msg:    "link operation failed: " + summary,
			Fields: map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role)},
		})
	})
}

func (s *Runtime) removeBindingsForVMLocked(id string) {
	kept := s.snap.Bindings[:0]
	for _, binding := range s.snap.Bindings {
		if binding.VMID != id {
			kept = append(kept, binding)
		}
	}
	s.snap.Bindings = kept
}

// LinkWhenReady links a sandbox and VM once both IDs refer to live resources.
// It is used by target creation, where either side may still be a local
// pending row returned before the lifecycle backend has produced the real ID.
func (s *Runtime) LinkWhenReady(sandboxID, vmID string, role BindingRole) {
	sandboxID = strings.TrimSpace(sandboxID)
	vmID = strings.TrimSpace(vmID)
	if sandboxID == "" || vmID == "" {
		return
	}
	if !isPendingSandboxID(sandboxID) && !isPendingVMID(vmID) {
		s.Bind(sandboxID, vmID, role)
		return
	}
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "vm link")
		return
	}
	s.enqueueCritical(func() {
		link := pendingLink{SandboxID: sandboxID, VMID: vmID, Role: role}
		if s.hasPendingLinkLocked(link) {
			return
		}
		s.pendingLinks = append(s.pendingLinks, link)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceSandboxMgr,
			Msg:    fmt.Sprintf("target link queued sbx=%s vm=%s", sandboxID, vmID),
			Fields: map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role)},
		})
		s.flushReadyPendingLinksLocked()
	})
}

func (s *Runtime) hasPendingLinkLocked(link pendingLink) bool {
	for _, existing := range s.pendingLinks {
		if existing.SandboxID == link.SandboxID && existing.VMID == link.VMID && existing.Role == link.Role {
			return true
		}
	}
	return false
}

func (s *Runtime) resolvePendingSandboxLinkLocked(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	for i := range s.pendingLinks {
		if s.pendingLinks[i].SandboxID == from {
			s.pendingLinks[i].SandboxID = to
		}
	}
	s.flushReadyPendingLinksLocked()
}

func (s *Runtime) resolvePendingVMLinkLocked(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	for i := range s.pendingLinks {
		if s.pendingLinks[i].VMID == from {
			s.pendingLinks[i].VMID = to
		}
	}
	s.flushReadyPendingLinksLocked()
}

func (s *Runtime) dropPendingLinksLocked(id string) {
	if id == "" || len(s.pendingLinks) == 0 {
		return
	}
	kept := s.pendingLinks[:0]
	for _, link := range s.pendingLinks {
		if link.SandboxID == id || link.VMID == id {
			continue
		}
		kept = append(kept, link)
	}
	s.pendingLinks = kept
}

func (s *Runtime) flushReadyPendingLinksLocked() {
	if len(s.pendingLinks) == 0 {
		return
	}
	kept := s.pendingLinks[:0]
	for _, link := range s.pendingLinks {
		if isPendingSandboxID(link.SandboxID) || isPendingVMID(link.VMID) {
			kept = append(kept, link)
			continue
		}
		s.bindLocked(link.SandboxID, link.VMID, link.Role)
		go s.bindVMLive(link.SandboxID, link.VMID, link.Role)
	}
	s.pendingLinks = kept
}

func isPendingSandboxID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), pendingSandboxPrefix)
}

func isPendingVMID(id string) bool {
	id = strings.TrimSpace(id)
	return strings.HasPrefix(id, pendingVMPrefix) || strings.HasPrefix(id, pendingBYOVMPrefix)
}

// Bind links a sandbox to a VM. The CLI stores one sandbox↔VM edge, so the
// TUI expands that edge into every advertised role the VM can satisfy.
func (s *Runtime) Bind(sandboxID, vmID string, role BindingRole) {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "vm link")
		return
	}
	s.enqueueCritical(func() {
		s.bindLocked(sandboxID, vmID, role)
	})
	if s.backend != nil {
		go s.bindVMLive(sandboxID, vmID, role)
	}
}

func (s *Runtime) bindLocked(sandboxID, vmID string, role BindingRole) {
	now := time.Now().UTC()
	roles := s.bindingRolesForVMLocked(vmID, role)
	kept := s.snap.Bindings[:0]
	var replacedVM string
	for _, b := range s.snap.Bindings {
		if b.SandboxID == sandboxID {
			if b.VMID != vmID && replacedVM == "" {
				replacedVM = b.VMID
			}
			continue
		}
		kept = append(kept, b)
	}
	s.snap.Bindings = kept
	for _, linkRole := range roles {
		s.snap.Bindings = append(s.snap.Bindings, Binding{
			SandboxID: sandboxID,
			VMID:      vmID,
			Role:      linkRole,
			Since:     now,
			Status:    BindingPending,
		})
	}
	fields := map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role), "roles": bindingRolesCSV(roles)}
	msg := fmt.Sprintf("link sbx=%s vm=%s roles=%s", sandboxID, vmID, fields["roles"])
	if replacedVM != "" {
		msg = fmt.Sprintf("relink sbx=%s vm=%s→%s roles=%s", sandboxID, replacedVM, vmID, fields["roles"])
		fields["prev_vm"] = replacedVM
	}
	s.snap.Logs = appendLog(s.snap.Logs, LogLine{
		Time: now, Level: LogInfo, Source: SourceSandboxMgr,
		Msg:    msg,
		Fields: fields,
	})
}

// Unbind removes the sandbox↔VM link. The CLI does not unlink individual
// roles, so removing any checked role clears all roles for that sandbox.
func (s *Runtime) Unbind(sandboxID, vmID string, role BindingRole) {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "vm unlink")
		return
	}
	s.enqueueCritical(func() {
		kept := s.snap.Bindings[:0]
		count := 0
		for _, b := range s.snap.Bindings {
			if b.SandboxID == sandboxID {
				count++
				continue
			}
			kept = append(kept, b)
		}
		s.snap.Bindings = kept
		if count > 0 {
			s.snap.Logs = appendLog(s.snap.Logs, LogLine{
				Time: time.Now().UTC(), Level: LogInfo, Source: SourceSandboxMgr,
				Msg:    fmt.Sprintf("unlink sbx=%s vm=%s roles=%d", sandboxID, vmID, count),
				Fields: map[string]string{"sbx": sandboxID, "vm": vmID, "role": string(role)},
			})
		}
	})
	if s.backend != nil {
		go s.unbindVMLive(sandboxID, vmID, role)
	}
}

// UnbindAll removes every link for the given (sandboxID, vmID) pair.
func (s *Runtime) UnbindAll(sandboxID, vmID string) {
	if s.backend == nil {
		s.backendUnavailable(SourceSandboxMgr, "vm unlink")
		return
	}
	s.enqueue(func() {
		kept := s.snap.Bindings[:0]
		count := 0
		for _, b := range s.snap.Bindings {
			if b.SandboxID == sandboxID && b.VMID == vmID {
				count++
				continue
			}
			kept = append(kept, b)
		}
		s.snap.Bindings = kept
		if count > 0 {
			s.snap.Logs = appendLog(s.snap.Logs, LogLine{
				Time: time.Now().UTC(), Level: LogInfo, Source: SourceSandboxMgr,
				Msg:    fmt.Sprintf("unlink-all sbx=%s vm=%s (%d edges)", sandboxID, vmID, count),
				Fields: map[string]string{"sbx": sandboxID, "vm": vmID},
			})
		}
	})
}

var bindingRoleOrder = []BindingRole{RoleTerminal, RoleBrowser, RoleCUA}

func vmSupportsRole(vm BYOVM, role BindingRole) bool {
	switch role {
	case RoleTerminal:
		return vm.HasCap("terminal_use")
	case RoleBrowser:
		return vm.HasCap("browser_use")
	case RoleCUA:
		return vm.HasCap("computer_use")
	}
	return false
}

func (s *Runtime) bindingRolesForVMLocked(vmID string, fallback BindingRole) []BindingRole {
	for _, vm := range s.snap.BYOVMs {
		if vm.ID == vmID {
			return bindingRolesForVM(vm, fallback)
		}
	}
	if fallback == "" {
		return nil
	}
	return []BindingRole{fallback}
}

func bindingRolesForVM(vm BYOVM, fallback BindingRole) []BindingRole {
	roles := make([]BindingRole, 0, len(bindingRoleOrder))
	for _, role := range bindingRoleOrder {
		if vmSupportsRole(vm, role) {
			roles = append(roles, role)
		}
	}
	if fallback != "" && !bindingRoleIn(fallback, roles) {
		roles = append(roles, fallback)
	}
	return roles
}

func bindingRoleIn(role BindingRole, roles []BindingRole) bool {
	for _, candidate := range roles {
		if candidate == role {
			return true
		}
	}
	return false
}

func bindingRolesCSV(roles []BindingRole) string {
	if len(roles) == 0 {
		return ""
	}
	parts := make([]string, 0, len(roles))
	for _, role := range roles {
		parts = append(parts, string(role))
	}
	return strings.Join(parts, ",")
}

func (s *Runtime) expandSingleLinkBindingsLocked() {
	if len(s.snap.Bindings) == 0 {
		return
	}
	vmByID := make(map[string]BYOVM, len(s.snap.BYOVMs))
	for _, vm := range s.snap.BYOVMs {
		vmByID[vm.ID] = vm
	}
	type linkKey struct {
		sandboxID string
		vmID      string
		role      BindingRole
	}
	seen := make(map[linkKey]struct{}, len(s.snap.Bindings))
	expanded := make([]Binding, 0, len(s.snap.Bindings)*len(bindingRoleOrder))
	for _, binding := range s.snap.Bindings {
		roles := []BindingRole{binding.Role}
		if vm, ok := vmByID[binding.VMID]; ok {
			roles = bindingRolesForVM(vm, binding.Role)
		}
		for _, role := range roles {
			if role == "" {
				continue
			}
			key := linkKey{sandboxID: binding.SandboxID, vmID: binding.VMID, role: role}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			expandedBinding := binding
			expandedBinding.Role = role
			expanded = append(expanded, expandedBinding)
		}
	}
	s.snap.Bindings = expanded
}

// deriveBindings refreshes per-side indexes on Sandbox.BoundVMs and
// BYOVM.BoundSandboxes, and recomputes each binding's Status based on
// the current VM health and capability advertisement. Must be called
// with s.mu held (write).
func (s *Runtime) deriveBindings() {
	vmByID := make(map[string]*BYOVM, len(s.snap.BYOVMs))
	for i := range s.snap.BYOVMs {
		vmByID[s.snap.BYOVMs[i].ID] = &s.snap.BYOVMs[i]
		s.snap.BYOVMs[i].BoundSandboxes = nil
	}
	sbxByID := make(map[string]*Sandbox, len(s.snap.Sandboxes))
	for i := range s.snap.Sandboxes {
		sbxByID[s.snap.Sandboxes[i].ID] = &s.snap.Sandboxes[i]
		s.snap.Sandboxes[i].BoundVMs = nil
	}

	for i := range s.snap.Bindings {
		b := &s.snap.Bindings[i]
		vm, vmOK := vmByID[b.VMID]
		_, sbxOK := sbxByID[b.SandboxID]
		switch {
		case !sbxOK, !vmOK:
			b.Status = BindingError
		case vm.SSH != SSHUp || vm.Agent != AgentInstalled:
			b.Status = BindingError
		case !vmSupportsRole(*vm, b.Role):
			b.Status = BindingError
		case b.Status == BindingPending && s.snap.Now.Sub(b.Since) < time.Second:
			b.Status = BindingPending
		default:
			b.Status = BindingActive
		}
		if sbx, ok := sbxByID[b.SandboxID]; ok {
			sbx.BoundVMs = append(sbx.BoundVMs, *b)
		}
		if vm, ok := vmByID[b.VMID]; ok {
			vm.BoundSandboxes = append(vm.BoundSandboxes, *b)
		}
	}
}
