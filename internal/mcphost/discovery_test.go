// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func discoveryMessage() value {
	return value{"jsonrpc": "2.0", "id": "probe", "method": "server/discover", "params": value{"_meta": value{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         value{"name": "sandbox", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": value{},
	}}}
}

func TestRelayDiscoveryHTTPRejectionAllowsLegacyHandshake(t *testing.T) {
	for _, status := range []int{400, 404, 405} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls, probes atomic.Int32
			server := testMCPServer(&calls)
			upstream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
			endpoint := rejectingDiscoveryServer(t, upstream, status, &probes)
			defer endpoint.Close()
			f := setupHostServer(t, localmcp.RegistryServer{URL: endpoint.URL, ExecutionHost: "host"})
			peer := newSandboxPeer(t, f)
			peer.open(t, "rpc", "math")
			peer.message(t, "rpc", value{"op": "rpc", "message": discoveryMessage()})
			reply := peer.read(t, "rpc")
			assertDiscoveryRejection(t, reply, status)
			peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "id": 2, "method": "initialize", "params": value{"protocolVersion": "2025-11-25", "capabilities": value{}, "clientInfo": value{"name": "sandbox", "version": "1"}}}})
			if reply = peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
				t.Fatalf("fallback initialize: %v", reply)
			}
			peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "method": "notifications/initialized"}})
			peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "id": 3, "method": "tools/list", "params": value{}}})
			if reply = peer.read(t, "rpc"); len(relay.Array(relay.Object(relay.Object(reply["message"])["result"])["tools"])) != 1 {
				t.Fatalf("fallback tools/list: %v", reply)
			}
			if probes.Load() != 1 || calls.Load() != 0 {
				t.Fatalf("unexpected replay or tool execution: probes=%d calls=%d", probes.Load(), calls.Load())
			}
		})
	}
}

func assertDiscoveryRejection(t *testing.T, reply value, status int) {
	t.Helper()
	message := relay.Object(reply["message"])
	wantCode := -32601
	if status == 400 {
		wantCode = -32600
	}
	if reply["op"] != "rpc" || message["id"] != "probe" || relay.Number(relay.Object(message["error"])["code"]) != float64(wantCode) || strings.Contains(fmt.Sprint(reply), "PRIVATE") {
		t.Fatalf("unsafe or fatal discovery response: %v", reply)
	}
}

func requestMethod(t *testing.T, r *http.Request) string {
	t.Helper()
	if r.Method != http.MethodPost {
		return ""
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
		return ""
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	var message value
	if err := json.Unmarshal(body, &message); err != nil {
		t.Error(err)
		return ""
	}
	return relay.Text(message["method"])
}

func rejectingDiscoveryServer(t *testing.T, upstream http.Handler, status int, probes *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestMethod(t, r) == "server/discover" {
			probes.Add(1)
			http.Error(w, "PRIVATE_UPSTREAM_DIAGNOSTIC", status)
			return
		}
		upstream.ServeHTTP(w, r)
	}))
}

func TestRelayDoesNotRecoverOtherHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		method string
		status int
		code   string
	}{
		{"server/discover", 401, "mcp_auth_required"},
		{"server/discover", 403, "mcp_access_denied"},
		{"server/discover", 429, "mcp_http_error"},
		{"server/discover", 500, "mcp_http_error"},
		{"tools/call", 400, "mcp_http_error"},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.method, tc.status), func(t *testing.T) {
			var requests atomic.Int32
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				http.Error(w, "PRIVATE_UPSTREAM_DIAGNOSTIC", tc.status)
			}))
			defer endpoint.Close()
			f := setupHostServer(t, localmcp.RegistryServer{URL: endpoint.URL, ExecutionHost: "host"})
			message := discoveryMessage()
			if tc.method == "tools/call" {
				call := prepareApprovedCall(t, f)
				message = callMessage(call["args"])
			}
			peer := newSandboxPeer(t, f)
			peer.open(t, "rpc", "math")
			peer.message(t, "rpc", value{"op": "rpc", "message": message})
			reply := peer.read(t, "rpc")
			if reply["op"] != "error" || reply["code"] != tc.code || strings.Contains(fmt.Sprint(reply), "PRIVATE") {
				t.Fatalf("unexpected recovery or unsafe error: %v", reply)
			}
			if requests.Load() != 1 {
				t.Fatalf("request retried %d times", requests.Load())
			}
		})
	}
}

func TestModernRelayTaskConsentExecutesWithoutPerCallApproval(t *testing.T) {
	var calls, initializes atomic.Int32
	server := testMCPServer(&calls)
	upstream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestMethod(t, r) == "initialize" {
			initializes.Add(1)
		}
		upstream.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	f := setupHostServer(t, localmcp.RegistryServer{URL: endpoint.URL, ExecutionHost: "host"})
	f.transaction(t, func(tx *relay.LedgerTx) (value, error) {
		scope, err := tx.Get("scope", f.scopeID)
		if err != nil {
			return nil, err
		}
		scope["approve_tools"] = true
		return nil, tx.Put("scope", f.scopeID, scope)
	})
	peer := newSandboxPeer(t, f)
	peer.open(t, "rpc", "math")
	peer.message(t, "rpc", value{"op": "rpc", "message": discoveryMessage()})
	if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
		t.Fatalf("modern discover failed: %v", reply)
	}
	meta := relay.Object(relay.Object(discoveryMessage()["params"])["_meta"])
	peer.message(t, "rpc", value{"op": "rpc", "message": value{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": value{"_meta": meta}}})
	if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
		t.Fatalf("modern list failed: %v", reply)
	}
	for _, id := range []int{3, 4} {
		message := callMessage(value{"a": 42})
		message["id"] = id
		metadata := relay.CopyValue(meta)
		metadata["noca.relay"] = value{"call_id": "logical-call"}
		relay.Object(message["params"])["_meta"] = metadata
		peer.message(t, "rpc", value{"op": "rpc", "message": message})
		if reply := peer.read(t, "rpc"); relay.Object(relay.Object(reply["message"])["result"]) == nil {
			t.Fatalf("automatic call failed: %v", reply)
		}
	}
	if calls.Load() != 1 || initializes.Load() != 0 {
		t.Fatalf("calls=%d legacy initializes=%d", calls.Load(), initializes.Load())
	}
	audit := f.transaction(t, func(tx *relay.LedgerTx) (value, error) { return relay.Audit(tx, "sandbox", "task") })
	records := relay.Array(audit["calls"])
	if len(records) != 1 || relay.Object(records[0])["state"] != "completed" || relay.Object(records[0])["authorization"] != "task" {
		t.Fatalf("missing task-consent audit: %v", records)
	}
}
