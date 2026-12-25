// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNativeCheckStdioWithoutHostAgent(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_STDIO_TEST_CHILD", "1")
	t.Setenv("MCP_STDIO_TEST_VALUE", "host-value")
	path := writeRegistry(t, "math", localmcp.RegistryServer{
		Command: executable, Args: []string{"-test.run=^TestStdioMCPServerHelper$"},
		EnvVars: map[string]string{"MCP_STDIO_TEST_INJECTED": "MCP_STDIO_TEST_VALUE"},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result, err := Check(ctx, path, "math", ConnectOptions{})
	if err != nil || result["tool_count"] != 1 || result["transport"] != "stdio" {
		t.Fatalf("stdio check=%v, error=%v", result, err)
	}
}

func TestStdioMCPServerHelper(t *testing.T) {
	if os.Getenv("MCP_STDIO_TEST_CHILD") != "1" {
		return
	}
	if os.Getenv("MCP_STDIO_TEST_INJECTED") != "host-value" {
		os.Exit(2)
	}
	var calls atomic.Int32
	if err := testMCPServer(&calls).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestNativeCheckHTTPFailuresSuppressUpstreamDiagnostics(t *testing.T) {
	for status, code := range map[int]string{401: "mcp_auth_required", 403: "mcp_access_denied", 404: "mcp_endpoint_not_found", 500: "mcp_http_error"} {
		t.Run(code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("PRIVATE_UPSTREAM_DIAGNOSTIC"))
			}))
			defer server.Close()
			registry := writeRegistry(t, "docs", localmcp.RegistryServer{URL: server.URL + "/mcp"})
			_, err := Check(t.Context(), registry, "docs", ConnectOptions{})
			if errorCode(err) != code || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatalf("unsafe or incorrect failure: %v", err)
			}
		})
	}
}

func TestEnvironmentFailureIncludesNameWithoutValue(t *testing.T) {
	t.Setenv("MCP_TEST_INVALID", "PRIVATE\nVALUE")
	_, err := environment("MCP_TEST_INVALID")
	payload := errorPayload(err)
	if payload["variable"] != "MCP_TEST_INVALID" || payload["code"] != "mcp_environment_invalid" || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("environment failure=%v", payload)
	}
}

func TestOAuthTokenRedirectCannotLeakBody(t *testing.T) {
	var contacted atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	resp, err := oauthHTTPClient(nil).PostForm(origin.URL, url.Values{"refresh_token": {"PRIVATE"}})
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil || contacted.Load() {
		t.Fatal("OAuth redirected a token body to another origin")
	}
}

func TestOAuthBindingsDoNotReuseCredentials(t *testing.T) {
	f := newOAuthTestServer(t)
	s := localmcp.RegistryServer{URL: f.server.URL + "/mcp", OAuth: &localmcp.OAuthConfig{Scopes: []string{"read"}}}
	registry := writeRegistry(t, "docs", s)
	_, err := Check(t.Context(), registry, "docs", ConnectOptions{Interactive: true, OpenBrowser: func(address string) bool {
		return completeTestOAuth(t, address)
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.OAuth.Scopes = []string{"write"}
	if err := localmcp.SaveRegistry(registry, localmcp.Registry{Servers: map[string]localmcp.RegistryServer{"docs": s}}); err != nil {
		t.Fatal(err)
	}
	_, err = Check(t.Context(), registry, "docs", ConnectOptions{})
	if errorCode(err) != "mcp_auth_required" {
		t.Fatalf("reused credentials from another scope binding: %v", err)
	}
}

func TestRevokedScopeAndExpiredOrDeniedApprovalCannotDispatch(t *testing.T) {
	for _, mode := range []string{"scope_revoked", "approval_expired", "approval_denied"} {
		t.Run(mode, func(t *testing.T) {
			f := setupHost(t)
			call := prepareApprovedCall(t, f)
			f.transaction(t, func(tx *relay.LedgerTx) (value, error) {
				return nil, invalidateApproval(tx, f, mode)
			})
			_, err := f.ledger.Transaction(t.Context(), func(tx *relay.LedgerTx) (value, error) {
				_, err := authorize(tx, f.scopeID, f.scope, "math", callMessage(call["args"]))
				return nil, err
			})
			if err == nil {
				t.Fatal("invalid approval dispatched")
			}
		})
	}
}

func invalidateApproval(tx *relay.LedgerTx, f hostFixture, mode string) error {
	kind, key := "call", relay.Digest([]any{"sandbox", "task", "logical-call"})
	if mode == "scope_revoked" {
		kind, key = "scope", f.scopeID
	}
	record, err := tx.Get(kind, key)
	if err != nil {
		return err
	}
	switch mode {
	case "scope_revoked":
		record["revoked"] = true
	case "approval_expired":
		record["expires"] = relay.Now() - 1
	case "approval_denied":
		record["state"] = "denied"
	}
	return tx.Put(kind, key, record)
}

func TestRegistrationAndCatalogChangesInvalidateApproval(t *testing.T) {
	f := setupHost(t)
	call := prepareApprovedCall(t, f)
	f.transaction(t, func(tx *relay.LedgerTx) (value, error) {
		return nil, catalog(tx, f.scope, "math", []any{value{"name": "add", "inputSchema": value{"type": "object"}}}, nil)
	})
	_, err := f.ledger.Transaction(t.Context(), func(tx *relay.LedgerTx) (value, error) {
		_, err := authorize(tx, f.scopeID, f.scope, "math", callMessage(call["args"]))
		return nil, err
	})
	if errorCode(err) != "mcp_relay_approval_required" {
		t.Fatalf("schema drift accepted: %v", err)
	}
	if err := localmcp.SaveRegistry(f.registry, localmcp.Registry{Servers: map[string]localmcp.RegistryServer{
		"math": {URL: "http://localhost/changed", ExecutionHost: "host"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := registration(f.registry, f.scope, "math"); errorCode(err) != "mcp_relay_scope_changed" {
		t.Fatalf("registration drift accepted: %v", err)
	}
}

func TestLinkedLedgerAndOversizedFramesAreRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires a Windows privilege")
	}
	dir := fixtureDirectory(t)
	if err := os.Symlink(fixtureDirectory(t), filepath.Join(dir, "relay-control")); err != nil {
		t.Fatal(err)
	}
	if _, err := openLedger(t.Context(), filepath.Join(dir, "servers.yaml")); err == nil {
		t.Fatal("accepted linked ledger")
	}
	var out bytes.Buffer
	w := &relay.FrameWriter{Writer: &out}
	if err := w.Send(value{"payload": strings.Repeat("x", relay.MaxFrame)}); errorCode(err) != "mcp_relay_frame_too_large" || out.Len() != 0 {
		t.Fatal("oversized frame reached the wire")
	}
}

func TestBindIdentityWithJSONNumbersMatchesListenerPeer(t *testing.T) {
	f := setupHost(t)
	identity := relay.CopyValue(relay.Object(f.scope["identity"]))
	identity["pid"], identity["uid"] = json.Number("123"), json.Number("10002")
	if _, err := relay.Control(t.Context(), f.registry, value{"op": "bind", "identity": identity}, Hooks()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.ledger.Authenticate(t.Context(), f.proof(t, value{"op": "open"}), value{"pid": json.Number("123"), "uid": json.Number("10002")}); err != nil {
		t.Fatalf("native runtime binding rejected listener peer: %v", err)
	}
}

func TestNativeScopeHonorsGoServerSelection(t *testing.T) {
	f := setupHost(t)
	_, err := relay.Control(t.Context(), f.registry, value{
		"op": "scope", "target": "sandbox", "task": "discovery", "kind": "discovery",
		"servers": []string{"unregistered"},
	}, Hooks())
	if errorCode(err) != "mcp_relay_scope_changed" {
		t.Fatalf("native server selection was ignored: %v", err)
	}
}

func TestInvalidHostConfigNeverConnectsOrOpensBrowser(t *testing.T) {
	var contacted atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Store(true)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	registry := writeRegistry(t, "docs", localmcp.RegistryServer{
		URL: upstream.URL, OAuth: &localmcp.OAuthConfig{CallbackHost: "0.0.0.0"},
	})
	_, err := Check(t.Context(), registry, "docs", ConnectOptions{Interactive: true, OpenBrowser: func(string) bool {
		t.Error("invalid callback host reached browser launch")
		return false
	}})
	if errorCode(err) != "mcp_configuration_error" || contacted.Load() {
		t.Fatalf("invalid config reached upstream: %v", err)
	}
}

func TestOAuthRefreshLockHonorsCancellation(t *testing.T) {
	registry := filepath.Join(fixtureDirectory(t), "servers.yaml")
	store, err := openOAuthStore(t.Context(), registry, "docs", localmcp.RegistryServer{
		URL: "https://example.com/mcp", OAuth: &localmcp.OAuthConfig{},
	})
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := store.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	if release, err := store.lock(ctx); err == nil {
		release()
		t.Fatal("acquired an already held refresh lock")
	}
	if time.Since(started) > time.Second {
		t.Fatal("refresh lock ignored check/relay cancellation")
	}
}
