// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import "ansy/oca/internal/relay"

type dispatch struct {
	key            string
	saved, message value
}

func authorize(tx *relay.LedgerTx, scopeID string, scope value, name string, message value) (dispatch, error) {
	result := dispatch{message: message}
	switch message["method"] {
	case "initialize", "server/discover", "ping", "tools/list", "notifications/initialized", "notifications/cancelled", "notifications/progress":
		return result, nil
	}
	if message["method"] != "tools/call" || scope["kind"] != "task" || message["id"] == nil {
		return result, relay.Failure("relay_method_denied")
	}
	cat, err := tx.Get("catalog", catalogID(scope, name))
	if err != nil {
		return result, err
	}
	params, callID, err := callParameters(cat, relay.Object(message["params"]))
	if err != nil {
		return result, err
	}
	args := params["arguments"]
	if args == nil {
		args = value{}
	}
	actual, err := callDescription(scope, cat, name, relay.Text(params["name"]), args)
	if err != nil {
		return result, err
	}
	if err := authorizeTaskCall(tx, scopeID, callID, name, params, actual, args); err != nil {
		return result, err
	}
	result.key, result.saved, err = relay.Claim(tx, scopeID, callID, actual)
	if err != nil {
		return result, err
	}
	result.message = relay.CopyValue(message)
	result.message["params"] = params
	return result, nil
}

func authorizeTaskCall(tx *relay.LedgerTx, scopeID, callID, name string, params, actual value, args any) error {
	// Task-wide consent still creates a per-call ledger record. Claims retain
	// argument/schema binding and the same no-replay behavior as manual approval.
	current, err := relay.ActiveScope(tx, scopeID, true)
	if err != nil {
		return err
	}
	if current["approve_tools"] == true {
		key := relay.Digest([]any{current["target"], current["task"], callID})
		old, err := tx.Get("call", key)
		if err != nil {
			return err
		}
		if old == nil {
			record := relay.CopyValue(actual)
			record["call_id"], record["args"] = callID, args
			record["tool"] = "mcp_" + name + "_" + relay.Text(params["name"])
			record["target"], record["task"] = current["target"], current["task"]
			record["state"], record["expires"] = "authorized", current["expires"]
			record["authorization"] = "task"
			if err = tx.Put("call", key, record); err != nil {
				return err
			}
		}
	}
	return nil
}

func callParameters(cat, params value) (value, string, error) {
	for k := range params {
		if k != "name" && k != "arguments" && k != "_meta" {
			return nil, "", relay.Failure("relay_method_denied")
		}
	}
	metadata := relay.CopyValue(relay.Object(params["_meta"]))
	approval := relay.Object(metadata["noca.relay"])
	if !relay.ExactKeys(approval, "call_id") || relay.Text(approval["call_id"]) == "" {
		return nil, "", relay.Failure("relay_approval_required")
	}
	delete(metadata, "noca.relay")
	if p, ok := metadata["progressToken"]; ok && !progressToken(p) {
		return nil, "", relay.Failure("relay_method_denied")
	}
	delete(metadata, "progressToken")
	for k := range metadata {
		if !protocolKeys[k] {
			return nil, "", relay.Failure("relay_method_denied")
		}
	}
	if cat == nil {
		return nil, "", relay.Failure("relay_catalog_unavailable")
	}
	if !relay.Equal(metadata, cat["protocol"]) {
		return nil, "", relay.Failure("relay_approval_required")
	}
	params = relay.CopyValue(params)
	delete(params, "_meta")
	if len(metadata) > 0 {
		params["_meta"] = metadata
	}
	return params, relay.Text(approval["call_id"]), nil
}

func progressToken(v any) bool {
	if _, ok := v.(string); ok {
		return true
	}
	return relay.Integer(v)
}

func denial(tx *relay.LedgerTx, scope value, name string, message value, err error) error {
	return tx.Put("denial", relay.Identifier(), value{"target": scope["target"], "task": scope["task"], "server": name, "method": message["method"], "code": errorCode(err), "timestamp": relay.Now()})
}
