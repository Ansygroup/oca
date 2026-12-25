// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ansy/oca/internal/credentials"
	"ansy/oca/internal/localmcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type savedBackend struct {
	values map[string][]byte
	err    error
}

func (b *savedBackend) Read(_ context.Context, ref string) ([]byte, error) {
	if b.err != nil {
		return nil, b.err
	}
	if data, ok := b.values[ref]; ok {
		return data, nil
	}
	return nil, credentials.ErrMissing
}
func (b *savedBackend) Create(_ context.Context, ref string, value []byte) error {
	b.values[ref] = append([]byte(nil), value...)
	return nil
}
func (b *savedBackend) Delete(_ context.Context, ref string) error {
	delete(b.values, ref)
	return nil
}
func (b *savedBackend) Probe(context.Context) error { return b.err }

func setupSavedCredentials(t *testing.T) (*credentials.Store, *savedBackend) {
	t.Helper()
	backend := &savedBackend{values: map[string][]byte{}}
	store := &credentials.Store{Root: fixtureDirectory(t), Backend: backend}
	if _, err := store.Configure(t.Context(), "secret-service"); err != nil {
		t.Fatal(err)
	}
	previous := credentialStore
	credentialStore = func() *credentials.Store { return store }
	t.Cleanup(func() { credentialStore = previous })
	return store, backend
}

func savedReference(t *testing.T, store *credentials.Store, value string) string {
	t.Helper()
	ref, err := store.Create(t.Context(), "mcp", "test", []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestStoredHTTPHeadersReachNativeMCPWithoutHostAgent(t *testing.T) {
	store, _ := setupSavedCredentials(t)
	authorization := savedReference(t, store, "Bearer synthetic-stored-token")
	header := savedReference(t, store, "synthetic-header")
	var calls atomic.Int32
	server := testMCPServer(&calls)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-stored-token" || r.Header.Get("X-Credential") != "synthetic-header" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	for _, useAuthorizationHeader := range []bool{false, true} {
		s := localmcp.RegistryServer{URL: endpoint.URL, AuthorizationRef: authorization, HeadersRef: map[string]string{"X-Credential": header}}
		if useAuthorizationHeader {
			s.AuthorizationRef = ""
			s.HeadersRef["Authorization"] = authorization
		}
		registry := writeRegistry(t, "math", s)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		data, err := Check(ctx, registry, "math", ConnectOptions{})
		cancel()
		if err != nil || data["tool_count"] != 1 || calls.Load() != 0 {
			t.Fatalf("saved HTTP credentials did not reach catalog check: %v, %v", data, err)
		}
	}
}

func TestStoredEnvironmentReachesNativeStdioMCP(t *testing.T) {
	store, _ := setupSavedCredentials(t)
	ref := savedReference(t, store, "host-value")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_STDIO_TEST_CHILD", "1")
	t.Setenv("MCP_STDIO_TEST_INJECTED", "wrong-inherited-value")
	registry := writeRegistry(t, "math", localmcp.RegistryServer{
		Command: executable, Args: []string{"-test.run=^TestStdioMCPServerHelper$"},
		EnvRef: map[string]string{"MCP_STDIO_TEST_INJECTED": ref},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	data, err := Check(ctx, registry, "math", ConnectOptions{})
	if err != nil || data["tool_count"] != 1 {
		t.Fatalf("saved environment did not reach stdio server: %v, %v", data, err)
	}
	raw, err := os.ReadFile(registry)
	if err != nil || strings.Contains(string(raw), "host-value") {
		t.Fatal("registry contains resolved credential")
	}
}

func TestStoredCredentialRotationInvalidatesApprovals(t *testing.T) {
	store, _ := setupSavedCredentials(t)
	first := savedReference(t, store, "first-token")
	second := savedReference(t, store, "second-token")
	for _, field := range []string{"authorization", "headers", "environment"} {
		t.Run(field, func(t *testing.T) {
			server := func(ref string) localmcp.RegistryServer {
				s := localmcp.RegistryServer{URL: "http://localhost/mcp"}
				switch field {
				case "authorization":
					s.AuthorizationRef = ref
				case "headers":
					s.HeadersRef = map[string]string{"Authorization": ref}
				case "environment":
					s.URL, s.Command = "", "test-command"
					s.EnvRef = map[string]string{"API_TOKEN": ref}
				}
				return s
			}
			fixture := setupHostServer(t, server(first))
			if err := localmcp.SaveRegistry(fixture.registry, localmcp.Registry{Servers: map[string]localmcp.RegistryServer{"math": server(second)}}); err != nil {
				t.Fatal(err)
			}
			if _, err := registration(fixture.registry, fixture.scope, "math"); errorCode(err) != "mcp_relay_scope_changed" {
				t.Fatalf("credential rotation kept old approvals valid: %v", err)
			}
		})
	}
}

func TestLockedStoredCredentialDoesNotCreateMCPTransport(t *testing.T) {
	store, backend := setupSavedCredentials(t)
	ref := savedReference(t, store, "synthetic-secret")
	backend.err = credentials.ErrLocked
	transport, _, err := newTransport(t.Context(), "unused", "math", localmcp.RegistryServer{Command: "unused", EnvRef: map[string]string{"API_TOKEN": ref}}, ConnectOptions{})
	if transport != nil || !errors.Is(err, credentials.ErrLocked) {
		t.Fatalf("locked credential admitted an MCP transport: %v", err)
	}
}
