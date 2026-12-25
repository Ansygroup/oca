// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type sandboxPeer struct {
	fixture   hostFixture
	conn      net.Conn
	scanner   *bufio.Scanner
	contexts  map[string]value
	sequences map[string]int
}

func newSandboxPeer(t *testing.T, f hostFixture) *sandboxPeer {
	t.Helper()
	host, client := net.Pipe()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan error, 1)
	go func() {
		defer func() { _ = host.Close() }()
		done <- relay.Bridge(ctx, f.ledger, f.registry, []string{"math"}, host, host, func() error { return nil })
	}()
	t.Cleanup(func() { cancel(); _ = client.Close(); <-done })
	scanner := bufio.NewScanner(client)
	scanner.Buffer(make([]byte, 4096), relay.MaxFrame)
	return &sandboxPeer{f, client, scanner, map[string]value{}, map[string]int{}}
}
func (p *sandboxPeer) send(t *testing.T, v value) {
	t.Helper()
	if err := p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	b, err := relay.Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.conn.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}
func (p *sandboxPeer) open(t *testing.T, channel string, server any) {
	t.Helper()
	proof := p.fixture.proof(t, value{"op": "open", "server": server})
	p.contexts[channel] = relay.Object(proof["body"])
	p.send(t, value{"op": "open", "channel": channel, "auth": proof, "peer": value{"pid": 123, "uid": 10002}})
	if payload := p.read(t, channel); payload["op"] != "opened" {
		t.Fatalf("open failed: %+v", payload)
	}
}
func (p *sandboxPeer) message(t *testing.T, channel string, payload value) {
	t.Helper()
	body := relay.CopyValue(p.contexts[channel])
	body["nonce"], body["issued"], body["payload"] = relay.Identifier(), relay.Now(), payload
	proof, err := relay.Sign(p.fixture.runtime, body)
	if err != nil {
		t.Fatal(err)
	}
	p.send(t, value{"op": "message", "channel": channel, "auth": proof})
}
func (p *sandboxPeer) read(t *testing.T, channel string) value {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if !p.scanner.Scan() {
		t.Fatalf("relay ended: %v", p.scanner.Err())
	}
	v, err := relay.Decode(p.scanner.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	frame := relay.Object(v)
	if frame["channel"] != channel || frame["op"] != "message" {
		t.Fatalf("unexpected relay frame %+v", frame)
	}
	body, err := relay.Verify(relay.Object(relay.Object(frame["message"])["auth"]), relay.PublicKey(p.fixture.ledger.Signer))
	if err != nil {
		t.Fatal(err)
	}
	p.sequences[channel]++
	for _, key := range []string{"scope", "generation", "channel"} {
		if body[key] != p.contexts[channel][key] {
			t.Fatal("response context changed")
		}
	}
	if relay.Number(body["sequence"]) != float64(p.sequences[channel]) {
		t.Fatal("response sequence changed")
	}
	return relay.Object(body["payload"])
}

func TestNativeRelayEndToEndPreservesApprovalsAndCachedOutcomes(t *testing.T) {
	var calls atomic.Int32
	server := testMCPServer(&calls)
	endpoint := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(endpoint.Close)
	f := setupHostServer(t, localmcp.RegistryServer{URL: endpoint.URL, ExecutionHost: "host"})
	peer := newSandboxPeer(t, f)
	peer.open(t, "rpc", "math")
	peer.open(t, "control", nil)
	peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": value{"protocolVersion": "2025-11-25", "capabilities": value{}, "clientInfo": value{"name": "sandbox", "version": "1"}}}})
	if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
		t.Fatalf("initialization failed: %+v", reply)
	}
	peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "method": "notifications/initialized"}})
	peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": value{}}})
	if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
		t.Fatalf("catalog failed: %+v", reply)
	}
	peer.message(t, "rpc", value{"op": "rpc", "message": callMessage(value{"a": 42})})
	if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["error"])["message"] != "mcp_relay_approval_required" {
		t.Fatalf("unapproved call passed: %+v", reply)
	}
	call := value{"call_id": "logical-call", "tool": "mcp_math_add", "args": value{"a": 42}, "step_id": "step", "profile": "executor"}
	peer.message(t, "control", value{"op": "control", "method": "prepare", "request_id": "approval", "calls": []any{call}})
	if reply := peer.read(t, "control"); relay.Object(reply["result"])["call_count"] == nil {
		t.Fatalf("prepare failed: %+v", reply)
	}
	f.transaction(t, func(tx *relay.LedgerTx) (value, error) {
		return relay.Decide(tx, value{"target": "sandbox", "task": "task", "request_id": "approval", "decision": "approve", "calls": []any{call}})
	})
	for _, id := range []int{3, 4} {
		message := callMessage(value{"a": 42})
		message["id"] = id
		peer.message(t, "rpc", value{"op": "rpc", "message": message})
		if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
			t.Fatalf("approved call failed: %+v", reply)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("logical call executed %d times", calls.Load())
	}
	peer.message(t, "control", value{"op": "control", "method": "complete", "outcome": value{"ok": true, "status": "succeeded"}})
	if reply := peer.read(t, "control"); relay.Object(reply["result"])["recorded"] != true {
		t.Fatalf("completion failed: %+v", reply)
	}
}
