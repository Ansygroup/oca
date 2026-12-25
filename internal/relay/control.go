// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"encoding/base64"
	"sort"
)

// Control executes host-owned authorization operations without an agent process.
func Control(ctx context.Context, registry string, request map[string]any, hooks Hooks) (map[string]any, error) {
	s, err := OpenLedger(ctx, registry)
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Db.Close() }()
	s.Hooks = hooks
	return s.Transaction(ctx, func(tx *LedgerTx) (value, error) { return s.control(tx, registry, request) })
}

func (s *Ledger) control(tx *LedgerTx, registry string, r value) (value, error) {
	target, task, request := Text(r["target"]), Text(r["task"]), Text(r["request_id"])
	scopeID := Digest([]any{target, task})
	switch r["op"] {
	case "scope":
		return s.CreateScope(tx, registry, r)
	case "bind":
		return BindIdentity(tx, Object(r["identity"]))
	case "outcome":
		v, err := tx.Get("launch", Text(r["scope"]))
		return value{"outcome": v}, err
	case "view":
		v, err := tx.Get("batch", Digest([]any{target, task, request}))
		return value{"batch": v}, err
	case "decide":
		return Decide(tx, r)
	case "audit":
		return Audit(tx, target, task)
	case "revoke":
		v, err := tx.Get("scope", scopeID)
		if err != nil {
			return nil, err
		}
		if v != nil {
			v["revoked"] = true
			if err = tx.Put("scope", scopeID, v); err != nil {
				return nil, err
			}
		}
		return value{"revoked": true}, nil
	default:
		return nil, Failure("relay_method_denied")
	}
}

func (s *Ledger) CreateScope(tx *LedgerTx, registry string, r value) (value, error) {
	target, task := Text(r["target"]), Text(r["task"])
	kind := Text(r["kind"])
	if kind == "" {
		kind = "task"
	}
	if target == "" || task == "" || (kind != "task" && kind != "discovery") {
		return nil, Failure("relay_configuration_error")
	}
	relay, err := tx.Get("relay", target)
	if err != nil {
		return nil, err
	}
	if relay == nil || Number(relay["expires"]) < Now() {
		return nil, Failure("relay_unavailable")
	}
	servers, err := s.Hooks.Scope(registry, r, relay)
	if err != nil {
		return nil, err
	}
	id := Digest([]any{target, task})
	scope, err := tx.Get("scope", id)
	if err != nil {
		return nil, err
	}
	if !ScopeMatches(scope, servers, relay, kind) {
		return nil, Failure("relay_scope_changed")
	}
	if err := ValidateScopeApproval(r, scope, kind); err != nil {
		return nil, err
	}
	if scope == nil {
		scope = value{"target": target, "task": task, "servers": servers, "kind": kind, "instance": relay["instance"], "revoked": false, "approve_tools": r["approve_tools"] == true}
	}
	scope["vm"] = relay["vm"]
	scope["epoch"], scope["expires"], scope["identity"] = relay["epoch"], Now()+4*3600, nil
	if err = tx.Remove("launch", id); err != nil {
		return nil, err
	}
	if err = tx.Put("scope", id, scope); err != nil {
		return nil, err
	}
	return value{"scope": id, "broker_key": PublicKey(s.Signer), "approve_tools": scope["approve_tools"] == true}, nil
}

func ScopeMatches(scope, servers, relay value, kind string) bool {
	if scope == nil {
		return true
	}
	return scope["revoked"] != true && Equal(scope["servers"], servers) && scope["instance"] == relay["instance"] && scope["kind"] == kind && Text(scope["vm"]) == Text(relay["vm"])
}

func ValidateScopeApproval(r, scope value, kind string) error {
	// Only this trusted host control path can establish task-wide consent.
	// A resume omits the field and retains the original policy.
	if policy, present := r["approve_tools"]; present {
		if _, ok := policy.(bool); !ok || kind != "task" || (scope != nil && (scope["approve_tools"] == true) != (policy == true)) {
			return Failure("relay_scope_changed")
		}
	}
	return nil
}

func BindIdentity(tx *LedgerTx, identity value) (value, error) {
	pk, err := base64.StdEncoding.Strict().DecodeString(Text(identity["public_key"]))
	if err != nil || len(pk) != 32 || !Integer(identity["pid"]) || !Integer(identity["uid"]) || Number(identity["pid"]) <= 0 || Number(identity["pid"]) != float64(int(Number(identity["pid"]))) || Number(identity["uid"]) < 0 || !HexID(Text(identity["generation"]), 32) {
		return nil, Failure("relay_access_denied")
	}
	id := Text(identity["scope"])
	scope, err := ActiveScope(tx, id, false)
	if err != nil {
		return nil, err
	}
	scope["identity"] = identity
	if err = tx.Put("scope", id, scope); err != nil {
		return nil, err
	}
	return value{"bound": true}, nil
}

func Audit(tx *LedgerTx, target, task string) (value, error) {
	scope, err := tx.Get("scope", Digest([]any{target, task}))
	if err != nil {
		return nil, err
	}
	result := value{"scope": scope}
	for kind, field := range map[string]string{"call": "calls", "denial": "denials"} {
		rows, err := tx.Rows(kind)
		if err != nil {
			return nil, err
		}
		items := []any{}
		keys := make([]string, 0, len(rows))
		for k := range rows {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := rows[k]
			if v["target"] == target && v["task"] == task {
				items = append(items, v)
			}
		}
		result[field] = items
	}
	return result, nil
}

func ProjectedCalls(batch value) []any {
	calls := []any{}
	for _, item := range Array(batch["calls"]) {
		call := Object(item)
		calls = append(calls, value{"call_id": call["call_id"], "tool": call["tool"], "args": call["args"], "step_id": call["step_id"], "profile": call["profile"]})
	}
	return calls
}

func Decide(tx *LedgerTx, r value) (value, error) {
	target, task := Text(r["target"]), Text(r["task"])
	batch, err := tx.Get("batch", Digest([]any{target, task, r["request_id"]}))
	if err != nil {
		return nil, err
	}
	if batch == nil || !Equal(ProjectedCalls(batch), r["calls"]) {
		return nil, Failure("relay_approval_changed")
	}
	decision := Text(r["decision"])
	if decision != "approve" && decision != "deny" {
		return nil, Failure("relay_access_denied")
	}
	for _, v := range Array(batch["calls"]) {
		if err = DecideCall(tx, target, task, Object(v), decision); err != nil {
			return nil, err
		}
	}
	return value{"decision": decision, "call_count": len(Array(batch["calls"]))}, nil
}

func DecideCall(tx *LedgerTx, target, task string, call value, decision string) error {
	id := Digest([]any{target, task, call["call_id"]})
	record, err := tx.Get("call", id)
	if err != nil {
		return err
	}
	if record == nil {
		return Failure("relay_approval_changed")
	}
	state := "denied"
	if decision == "approve" {
		if Number(record["expires"]) < Now() {
			return Failure("relay_approval_expired")
		}
		switch record["state"] {
		case "completed", "dispatching", "unknown":
			return nil
		}
		state = "authorized"
	}
	if record["state"] != "pending" && record["state"] != state {
		return Failure("relay_approval_changed")
	}
	record["state"] = state
	return tx.Put("call", id, record)
}
