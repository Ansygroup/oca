// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import "context"

func Claim(tx *LedgerTx, scopeID, callID string, actual value) (string, value, error) {
	scope, err := ActiveScope(tx, scopeID, true)
	if err != nil {
		return "", nil, err
	}
	key := Digest([]any{scope["target"], scope["task"], callID})
	call, err := tx.Get("call", key)
	if err != nil {
		return "", nil, err
	}
	if call == nil || Number(call["expires"]) < Now() {
		return "", nil, Failure("relay_approval_required")
	}
	for k, v := range actual {
		if !Equal(call[k], v) {
			return "", nil, Failure("relay_approval_required")
		}
	}
	switch call["state"] {
	case "completed":
		return key, Object(call["outcome"]), nil
	case "dispatching", "unknown":
		return "", nil, Failure("relay_outcome_unknown")
	case "authorized":
		call["state"] = "dispatching"
	default:
		return "", nil, Failure("relay_approval_required")
	}
	return key, nil, tx.Put("call", key, call)
}

func (s *Ledger) Outcome(ctx context.Context, key string, message value) error {
	_, err := s.Transaction(ctx, func(tx *LedgerTx) (value, error) {
		v, err := tx.Get("call", key)
		if err != nil || v == nil || v["state"] != "dispatching" {
			return nil, err
		}
		v["state"] = "unknown"
		if message != nil {
			v["state"], v["outcome"] = "completed", message
		}
		return nil, tx.Put("call", key, v)
	})
	return err
}

func Finish(tx *LedgerTx, scopeID, generation string, outcome value) (value, error) {
	scope, err := ActiveScope(tx, scopeID, true)
	if err != nil {
		return nil, err
	}
	if Object(scope["identity"])["generation"] != generation || outcome == nil {
		return nil, Failure("relay_access_denied")
	}
	if err = tx.Put("launch", scopeID, outcome); err != nil {
		return nil, err
	}
	switch outcome["status"] {
	case "succeeded", "failed", "stopped":
		scope["revoked"] = true
	}
	if scope["kind"] == "discovery" {
		scope["revoked"] = true
	}
	scope["identity"] = nil
	if err = tx.Put("scope", scopeID, scope); err != nil {
		return nil, err
	}
	return value{"recorded": true}, nil
}
