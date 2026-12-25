// SPDX-License-Identifier: Apache-2.0

// Package vmrelay composes independent MCP and VM-transfer capabilities.
package vmrelay

import (
	"context"
	"encoding/json"
	"strings"

	"ansy/oca/internal/mcphost"
	"ansy/oca/internal/relay"
	"ansy/oca/internal/vmtransfer"
)

type value = map[string]any

func parseTransferRequest(args value) (vmtransfer.Request, error) {
	var r vmtransfer.Request
	for key := range args {
		switch key {
		case "direction", "source", "destination", "overwrite", "transfer_id":
		default:
			return r, relay.Failure("relay_arguments_invalid")
		}
	}
	if v, present := args["overwrite"]; present {
		if _, ok := v.(bool); !ok {
			return r, relay.Failure("relay_arguments_invalid")
		}
	}
	if args["transfer_id"] != nil {
		if _, ok := args["transfer_id"].(string); !ok {
			return r, relay.Failure("relay_arguments_invalid")
		}
	}
	data, err := json.Marshal(args)
	if err != nil || json.Unmarshal(data, &r) != nil {
		return r, relay.Failure("relay_arguments_invalid")
	}
	if (r.Direction != "upload" && r.Direction != "download") || r.Source == "" || len(r.Source) > 4096 || r.Destination == "" || len(r.Destination) > 4096 || strings.ContainsRune(r.Source, '\x00') || strings.ContainsRune(r.Destination, '\x00') {
		return r, relay.Failure("relay_arguments_invalid")
	}
	return r, nil
}
func describeTransferRequest(r vmtransfer.Request) value {
	// Approval records contain the model's arguments; execution includes SDK
	// defaults. Bind their normalized meaning so omitted optional fields match,
	// while every source, destination, overwrite and resume-ID change is denied.
	return value{"method": "transfer", "arguments": relay.Digest(r)}
}

func Hooks(broker *vmtransfer.Broker) relay.Hooks {
	hooks := mcphost.Hooks()
	hooks.Prepare = prepareTransfers
	hooks.Control = func(ctx context.Context, s *relay.Ledger, scope value, id string, p value) (value, error) {
		if p["method"] != "transfer" {
			return nil, relay.Failure("relay_method_denied")
		}
		return handle(ctx, s, broker, scope, id, p)
	}
	return hooks
}

func Control(ctx context.Context, registry string, r value) (value, error) {
	return relay.Control(ctx, registry, r, Hooks(nil))
}

func handle(ctx context.Context, s *relay.Ledger, broker *vmtransfer.Broker, scope value, scopeID string, p value) (value, error) {
	if broker == nil || scope["kind"] != "task" || relay.Text(scope["vm"]) == "" || scope["vm"] != broker.Binding {
		return nil, relay.Failure("transfer_unavailable")
	}
	method := relay.Text(p["action"])
	if method == "sources" {
		roots, err := broker.Inputs()
		if err != nil {
			return nil, relay.Failure("transfer_inputs_unavailable")
		}
		return value{"roots": roots}, nil
	}
	id := relay.Text(p["transfer_id"])
	var args vmtransfer.Request
	if method == "begin" {
		var err error
		args, id, err = beginTransfer(ctx, s, scope, scopeID, p)
		if err != nil {
			return nil, err
		}
	}

	entries, index, offset, err := transferChunk(p)
	if err != nil {
		return nil, err
	}

	result, err := broker.Handle(ctx, scopeID, relay.Text(scope["target"]), relay.Text(scope["task"]), method, id, args, entries, index, offset, relay.Text(p["data"]), func() error {
		return authorizeTransfer(ctx, s, scopeID, broker.Binding)
	})
	if err != nil {
		return nil, &relay.Error{Code: vmtransfer.SafeError(err).Error()}
	}
	if result["state"] == "completed" {
		if err = completeTransfer(ctx, s, scopeID, result); err != nil {
			return nil, err
		}
	}

	return result, nil
}

func prepareTransfers(tx *relay.LedgerTx, id, requestID string, calls []any) (value, error) {
	scope, err := relay.ActiveScope(tx, id, true)
	if err != nil {
		return nil, err
	}
	if scope["kind"] != "task" || len(calls) < 1 || len(calls) > 64 || requestID == "" {
		return nil, relay.Failure("relay_access_denied")
	}

	records := make([]any, len(calls))
	var mcpCalls []any
	var positions []int
	for i, v := range calls {
		call := relay.Object(v)
		if call["tool"] != "transfer_artifact" {
			mcpCalls = append(mcpCalls, call)
			positions = append(positions, i)
			continue
		}
		d, err := describeTransfer(call)
		if err != nil {
			return nil, err
		}
		records[i] = d
	}
	if len(mcpCalls) > 0 {
		described, err := mcphost.DescribeCalls(tx, scope, mcpCalls)
		if err != nil {
			return nil, err
		}
		for i, d := range described {
			records[positions[i]] = d
		}
	}

	return relay.PrepareBatch(tx, scope, requestID, records)
}

func beginTransfer(ctx context.Context, s *relay.Ledger, scope value, scopeID string, p value) (vmtransfer.Request, string, error) {
	raw := relay.Object(p["args"])
	args, err := parseTransferRequest(raw)
	if err != nil {
		return vmtransfer.Request{}, "", err
	}
	callID := relay.Text(p["call_id"])
	if callID == "" || len(callID) > 256 {
		return vmtransfer.Request{}, "", relay.Failure("relay_arguments_invalid")
	}
	actual := describeTransferRequest(args)
	_, err = s.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		return authorizeCall(tx, scope, scopeID, callID, raw, actual, args)
	})
	if err != nil {
		return vmtransfer.Request{}, "", err
	}
	return args, vmtransfer.ID(scopeID, callID), nil
}

func completeTransfer(ctx context.Context, s *relay.Ledger, scopeID string, result value) error {
	_, err := s.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		mapping, e := tx.Get("transfer-call", relay.Digest([]any{scopeID, result["transfer_id"]}))
		if e != nil {
			return nil, e
		}
		for key := range mapping {
			call, e := tx.Get("call", key)
			if e != nil {
				return nil, e
			}
			if call == nil {
				continue
			}
			approvalReceipt(call, result)
			call["state"] = "completed"
			call["outcome"] = value{"transfer_id": result["transfer_id"], "state": "completed"}
			if e = tx.Put("call", key, call); e != nil {
				return nil, e
			}
		}
		return nil, nil
	})
	if err != nil {
		return err
	}
	return nil
}

func transferChunk(p value) ([]vmtransfer.Entry, int, int64, error) {
	var entries []vmtransfer.Entry
	if v, ok := p["entries"]; ok {
		data, err := json.Marshal(v)
		if err != nil || json.Unmarshal(data, &entries) != nil {
			return nil, 0, 0, relay.Failure("relay_arguments_invalid")
		}
	}
	index, offset := 0, int64(0)
	if v, ok := p["index"]; ok {
		if !relay.Integer(v) || relay.Number(v) < 0 || relay.Number(v) > vmtransfer.MaxEntries {
			return nil, 0, 0, relay.Failure("relay_arguments_invalid")
		}
		index = int(relay.Number(v))
	}
	if v, ok := p["offset"]; ok {
		if !relay.Integer(v) || relay.Number(v) < 0 || relay.Number(v) > float64(vmtransfer.MaxBytes) {
			return nil, 0, 0, relay.Failure("relay_arguments_invalid")
		}
		offset = int64(relay.Number(v))
	}
	return entries, index, offset, nil
}

func authorizeTransfer(ctx context.Context, s *relay.Ledger, scopeID, binding string) error {
	_, e := s.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		current, e := relay.ActiveScope(tx, scopeID, true)
		if e != nil {
			return nil, e
		}
		if current["vm"] != binding {
			return nil, relay.Failure("transfer_link_changed")
		}
		return nil, nil
	})
	return e
}

func authorizeCall(tx *relay.LedgerTx, scope value, scopeID, callID string, raw, actual value, args vmtransfer.Request) (value, error) {
	current, err := relay.ActiveScope(tx, scopeID, true)
	if err != nil {
		return nil, err
	}
	key := relay.Digest([]any{scope["target"], scope["task"], callID})
	record, err := tx.Get("call", key)
	if err != nil {
		return nil, err
	}
	if record == nil && current["approve_tools"] == true && !args.Overwrite {
		record = relay.CopyValue(actual)
		record["call_id"] = callID
		record["tool"] = "transfer_artifact"
		record["args"] = raw
		record["target"] = scope["target"]
		record["task"] = scope["task"]
		record["state"] = "authorized"
		record["authorization"] = "task"
		record["expires"] = current["expires"]
		if err = tx.Put("call", key, record); err != nil {
			return nil, err
		}
	}
	if record == nil || relay.Number(record["expires"]) < relay.Now() || (record["state"] != "authorized" && record["state"] != "dispatching" && record["state"] != "completed") || record["method"] != "transfer" || record["arguments"] != actual["arguments"] {
		return nil, relay.Failure("relay_approval_required")
	}
	if record["state"] != "completed" {
		record["state"] = "dispatching"
	}
	if err := mapTransferCall(tx, scopeID, callID, key, args); err != nil {
		return nil, err
	}

	return nil, tx.Put("call", key, record)
}

func mapTransferCall(tx *relay.LedgerTx, scopeID, callID, key string, args vmtransfer.Request) error {
	transferID := vmtransfer.ID(scopeID, callID)
	if args.TransferID != "" {
		transferID = args.TransferID
	}
	mappingID := relay.Digest([]any{scopeID, transferID})
	mapping, err := tx.Get("transfer-call", mappingID)
	if err != nil {
		return err
	}
	if mapping == nil {
		mapping = value{}
	}
	mapping[key] = true
	if err = tx.Put("transfer-call", mappingID, mapping); err != nil {
		return err
	}
	return nil
}

func approvalReceipt(call, result value) {
	// Return host-owned approval provenance with the tool result so
	// later assessment need not infer approval from redacted history.
	if requestID := relay.Text(call["request"]); requestID != "" {
		result["approval"] = value{"kind": "explicit", "request_id": requestID, "call_id": call["call_id"]}
	} else if result["approval"] == nil {
		result["approval"] = value{"kind": "task"}
	}
}

func describeTransfer(call value) (value, error) {
	if !relay.ExactKeys(call, "call_id", "tool", "args", "step_id", "profile") || relay.Text(call["call_id"]) == "" {
		return nil, relay.Failure("relay_arguments_invalid")
	}
	args, e := parseTransferRequest(relay.Object(call["args"]))
	if e != nil {
		return nil, e
	}
	d := describeTransferRequest(args)
	for k, v := range call {
		d[k] = v
	}
	return d, nil
}
