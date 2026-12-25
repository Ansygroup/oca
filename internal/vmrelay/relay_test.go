// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmrelay

import (
	"context"
	"encoding/json"
	"ansy/oca/internal/relay"
	"ansy/oca/internal/vmtransfer"
	"os"
	"path/filepath"
	"testing"
)

func TestTransferApprovalBoundaries(t *testing.T) {
	t.Cleanup(relay.SetCredentialStorageForTesting(false))
	ctx := context.Background()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := relay.OpenLedger(ctx, filepath.Join(directory, "servers.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ledger.Db.Close() }()
	scopeID := vmtransfer.ID("sandbox", "task")
	scope := value{"kind": "task", "target": "sandbox", "task": "task", "vm": "binding", "epoch": "epoch", "expires": relay.Now() + 3600, "identity": value{"pid": 1}, "approve_tools": true}
	_, err = ledger.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		if e := tx.Put("relay", "sandbox", value{"epoch": "epoch", "expires": relay.Now() + 3600}); e != nil {
			return nil, e
		}
		return nil, tx.Put("scope", scopeID, scope)
	})
	if err != nil {
		t.Fatal(err)
	}
	broker := &vmtransfer.Broker{Directory: filepath.Join(t.TempDir(), "transfers"), Binding: "binding"}
	args := value{"direction": "upload", "source": "input", "destination": "output", "overwrite": false, "transfer_id": nil}
	// Empty directory avoids any file content or SSH in these authorization tests.
	payload := value{"action": "begin", "call_id": "call", "args": args, "entries": []vmtransfer.Entry{{Path: ".", Directory: true}}}
	result, err := handle(ctx, ledger, broker, scope, scopeID, payload)
	if err != nil {
		t.Fatal(err)
	}
	if result["state"] != "receiving" {
		t.Fatal(result)
	}
	args["destination"] = "changed"
	if _, err = handle(ctx, ledger, broker, scope, scopeID, payload); err == nil {
		t.Fatal("changed arguments accepted")
	}
	args["destination"] = "output"
	args["overwrite"] = true
	payload["call_id"] = "overwrite"
	if _, err = handle(ctx, ledger, broker, scope, scopeID, payload); err == nil {
		t.Fatal("approve-tools authorized overwrite")
	}
	// Explicit approval binds the exact argument digest.
	d := describeTransferRequest(vmtransfer.Request{Direction: "upload", Source: "input", Destination: "output", Overwrite: true})
	d["state"] = "authorized"
	d["request"] = "manual-request"
	d["call_id"] = "overwrite"
	d["expires"] = relay.Now() + 3600
	_, err = ledger.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		return nil, tx.Put("call", relay.Digest([]any{"sandbox", "task", "overwrite"}), d)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = handle(ctx, ledger, broker, scope, scopeID, payload); err != nil {
		t.Fatal(err)
	}
	assertCompletedReceipt(t, ctx, ledger, broker, scope, scopeID)
	wrong := relay.CopyValue(scope)
	wrong["kind"] = "discovery"
	if _, err = handle(ctx, ledger, broker, wrong, scopeID, payload); err == nil {
		t.Fatal("discovery allowed transfer")
	}
	wrong = relay.CopyValue(scope)
	wrong["vm"] = "other"
	if _, err = handle(ctx, ledger, broker, wrong, scopeID, payload); err == nil {
		t.Fatal("different VM allowed transfer")
	}
	_, err = ledger.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		scope["revoked"] = true
		return nil, tx.Put("scope", scopeID, scope)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = handle(ctx, ledger, broker, scope, scopeID, payload); err == nil {
		t.Fatal("revoked task allowed transfer")
	}
}

func TestApprovalNormalizesOnlyOptionalDefaults(t *testing.T) {
	raw := value{"direction": "upload", "source": "file", "destination": "out"}
	explicit := value{"direction": "upload", "source": "file", "destination": "out", "overwrite": false, "transfer_id": nil}
	a, e := parseTransferRequest(raw)
	if e != nil {
		t.Fatal(e)
	}
	b, e := parseTransferRequest(explicit)
	if e != nil || !relay.Equal(describeTransferRequest(a), describeTransferRequest(b)) {
		t.Fatal(a, b, e)
	}
	explicit["overwrite"] = true
	b, e = parseTransferRequest(explicit)
	if e != nil || relay.Equal(describeTransferRequest(a), describeTransferRequest(b)) {
		t.Fatal("overwrite not bound", e)
	}
	raw["command"] = "forbidden"
	if _, e = parseTransferRequest(raw); e == nil {
		t.Fatal("unknown argument accepted")
	}
}

func TestTransferScopeWithoutMCPServers(t *testing.T) {
	t.Cleanup(relay.SetCredentialStorageForTesting(false))
	ctx := context.Background()
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	registry := filepath.Join(dir, "servers.yaml")
	ledger, e := relay.OpenLedger(ctx, registry)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = ledger.Db.Close() }()
	ledger.Hooks = Hooks(nil)
	if _, e = ledger.RelayStart(ctx, "sandbox", "instance", nil, "vm-binding"); e != nil {
		t.Fatal(e)
	}
	result, e := ledger.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		return ledger.CreateScope(tx, registry, value{"target": "sandbox", "task": "transfer-only", "kind": "task", "approve_tools": true})
	})
	if e != nil || relay.Text(result["scope"]) == "" {
		t.Fatal(result, e)
	}
	_, e = ledger.Transaction(ctx, func(tx *relay.LedgerTx) (value, error) {
		scope, e := tx.Get("scope", relay.Text(result["scope"]))
		if e != nil {
			return nil, e
		}
		if scope["vm"] != "vm-binding" || len(relay.Object(scope["servers"])) != 0 {
			t.Fatalf("invalid transfer-only scope: %v", scope)
		}
		return nil, nil
	})
	if e != nil {
		t.Fatal(e)
	}
}

func assertCompletedReceipt(t *testing.T, ctx context.Context, ledger *relay.Ledger, broker *vmtransfer.Broker, scope value, scopeID string) {
	t.Helper()
	// Simulate a durable completed transfer and reconcile its signed status.
	id := vmtransfer.ID(scopeID, "overwrite")
	filename := filepath.Join(broker.Directory, id, "record.json")
	data, e := os.ReadFile(filename)
	if e != nil {
		t.Fatal(e)
	}
	var saved vmtransfer.Record
	if e = json.Unmarshal(data, &saved); e != nil {
		t.Fatal(e)
	}
	saved.State = "completed"
	data, e = json.Marshal(saved)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filename, data, 0600); e != nil {
		t.Fatal(e)
	}
	completed, e := handle(ctx, ledger, broker, scope, scopeID, value{"action": "status", "transfer_id": id})
	if e != nil {
		t.Fatal(e)
	}
	approval := relay.Object(completed["approval"])
	if approval["kind"] != "explicit" || approval["request_id"] != "manual-request" || approval["call_id"] != "overwrite" {
		t.Fatal(approval)
	}
}

func TestMixedApprovalBatchPreservesOrderAndSchemaValidation(t *testing.T) {
	t.Cleanup(relay.SetCredentialStorageForTesting(false))
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := relay.OpenLedger(t.Context(), filepath.Join(directory, "servers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ledger.Db.Close() }()
	scopeID := vmtransfer.ID("sandbox", "mixed")
	scope := value{"kind": "task", "target": "sandbox", "task": "mixed", "epoch": "epoch", "expires": relay.Now() + 3600, "identity": value{"pid": 1}, "servers": value{"math": "fingerprint"}}
	calls := []any{
		value{"call_id": "mcp-1", "tool": "mcp_math_add", "args": value{"a": 1}, "step_id": "step", "profile": "executor"},
		value{"call_id": "transfer", "tool": "transfer_artifact", "args": value{"direction": "upload", "source": "/tmp/input", "destination": "out"}, "step_id": "step", "profile": "executor"},
		value{"call_id": "mcp-2", "tool": "mcp_math_add", "args": value{"a": 2}, "step_id": "step", "profile": "executor"},
	}
	_, err = ledger.Transaction(t.Context(), func(tx *relay.LedgerTx) (value, error) {
		if err := seedMixedCatalog(tx, scopeID, scope); err != nil {
			return nil, err
		}
		return prepareTransfers(tx, scopeID, "mixed-batch", calls)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ledger.Transaction(t.Context(), func(tx *relay.LedgerTx) (value, error) {
		batch, err := tx.Get("batch", relay.Digest([]any{"sandbox", "mixed", "mixed-batch"}))
		if err != nil {
			return nil, err
		}
		if !relay.Equal(relay.ProjectedCalls(batch), calls) {
			t.Error("mixed batch order or arguments changed")
		}
		relay.Object(calls[2])["args"] = value{"a": "invalid"}
		return prepareTransfers(tx, scopeID, "invalid-batch", calls)
	})
	if relay.ErrorCode(err) != "mcp_relay_arguments_invalid" {
		t.Fatalf("invalid batch was not rejected: %v", err)
	}
}

func seedMixedCatalog(tx *relay.LedgerTx, scopeID string, scope value) error {
	if err := tx.Put("relay", "sandbox", value{"epoch": "epoch", "expires": relay.Now() + 3600}); err != nil {
		return err
	}
	if err := tx.Put("scope", scopeID, scope); err != nil {
		return err
	}
	schema := value{"type": "object", "properties": value{"a": value{"type": "integer"}}, "required": []any{"a"}}
	return tx.Put("catalog", relay.Digest([]any{"sandbox", "math", "fingerprint"}), value{"tools": value{"add": schema}, "protocol": value{}})
}
