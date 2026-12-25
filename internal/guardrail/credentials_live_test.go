// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guardrail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ansy/oca/internal/credentials"
)

func TestLiveGuardrailRuntimeCredential(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("NOCA_GUARDRAIL_CREDENTIAL_LIVE") != "1" {
		t.Skip("explicit Linux Docker qualification required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	container, err := inspectContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if container != nil {
		t.Skip("existing Guardrails container must not be replaced")
	}
	key := "nvapi-synthetic-live-guardrail-credential"
	t.Setenv("NVIDIA_API_KEY", key)
	m := Manager{Root: filepath.Join(t.TempDir(), "guardrails")}
	if err := m.installPolicy(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Port = port
	bridge, err := dockerOutput(ctx, nil, "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}")
	if err != nil {
		t.Fatal(err)
	}
	endpoint, calls := liveGuardrailProvider(t, cfg.Model, key, strings.TrimSpace(string(bridge)))
	cfg.Endpoint = endpoint
	if err := Save(m.configPath(), cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupLiveGuardrail(t, m) })
	for cycle := 0; cycle < 2; cycle++ {
		checkLiveGuardrailCycle(t, ctx, m, key)
	}
	if calls.Load() < 2 {
		t.Fatal("Guardrails did not authenticate its synthetic model requests")
	}
	t.Log("PASS: real Guardrails container and authenticated synthetic provider, memory-backed key mount, no secret in Docker metadata, stop cleanup and restart")
}

func liveGuardrailProvider(t *testing.T, model, key, bridge string) (string, *atomic.Int64) {
	t.Helper()
	provider, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int64{}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]string{{"id": model, "object": "model", "owned_by": "qualification"}}})
			return
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "synthetic-guardrail-proof", "object": "chat.completion", "created": 1, "model": model, "choices": []map[string]any{{"index": 0, "message": map[string]string{"role": "assistant", "content": "No"}, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
	})}
	go func() { _ = server.Serve(provider) }()
	t.Cleanup(func() { _ = server.Close() })
	return fmt.Sprintf("http://%s:%d/v1", bridge, provider.Addr().(*net.TCPAddr).Port), calls
}

func cleanupLiveGuardrail(t *testing.T, m Manager) {
	t.Helper()

	if t.Failed() {
		output, _ := dockerOutput(context.Background(), nil, "logs", "--tail", "35", containerName)
		t.Log("synthetic Guardrails diagnostics:", string(output))
	}
	_, _ = m.Stop(context.Background())
	if container, err := inspectContainer(context.Background()); err == nil && container != nil && container.owned() {
		_, _ = dockerOutput(context.Background(), nil, "container", "rm", containerName)
	}
}

func checkLiveGuardrailCycle(t *testing.T, ctx context.Context, m Manager, key string) {
	t.Helper()
	started, err := m.Start(ctx)
	if err != nil || !started {
		t.Fatal("real Guardrails startup failed", err)
	}
	metadata, err := dockerOutput(ctx, nil, "container", "inspect", containerName)
	if err != nil || bytes.Contains(metadata, []byte(key)) {
		t.Fatal("Guardrails credential appears in Docker metadata", err)
	}
	root, err := credentials.RuntimeDirectory()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, credentials.RuntimeName("guardrail-api-key"))
	if _, err := credentials.ReadPrivate(path, false); err != nil {
		t.Fatal("private runtime source missing", err)
	}
	stopped, err := m.Stop(ctx)
	if err != nil || !stopped {
		t.Fatal("real Guardrails stop failed", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("stopped Guardrails retained runtime key")
	}
}
