// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"encoding/json"
	"fmt"
	"ansy/oca/internal/openshell"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// ─── Test 1: Full Routing Pipeline ────────────────────────────────────────────

// TestIntegration_FullRoutingPipeline tests the complete chain:
// config → proxy → mock upstream → response.
func TestIntegration_FullRoutingPipeline(t *testing.T) {
	// 1. Set up mock upstream that verifies model rewrite and returns a fixed response.
	var capturedModel string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		capturedModel, _ = payload["model"].(string)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintln(w, `{"id":"integration-resp","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"hello from upstream"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	// 2. Create config with a route pointing to the mock upstream.
	t.Setenv("INTEGRATION_API_KEY", "sk-integration-test")

	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"noca/planning": {Provider: "openai-prod", Model: "gpt-5", Timeout: 30},
		},
		Providers: map[string]Provider{
			"openai-prod": {
				Type:      "openai",
				BaseURL:   upstream.URL,
				APIKeyEnv: "INTEGRATION_API_KEY",
			},
		},
	}

	// 3. Create proxy.
	proxy := NewProxy(cfg)

	// 4. Send a request to the proxy.
	reqBody := `{"model":"noca/planning","messages":[{"role":"user","content":"plan something"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	assertIntegrationResponse(t, w, "hello from upstream")

	// Verify model was rewritten from alias to route model.
	if capturedModel != "gpt-5" {
		t.Errorf("expected upstream to receive model=gpt-5, got %q", capturedModel)
	}

	assertIntegrationProbe(t, proxy)

	// 7. Test config reload: add a new route and verify health shows updated count.
	// First check baseline health.
	healthReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	healthW := httptest.NewRecorder()
	proxy.ServeHTTP(healthW, healthReq)
	if healthW.Code != http.StatusOK {
		t.Fatalf("health before reload: expected 200, got %d", healthW.Code)
	}
	var healthBody map[string]any
	if err := json.NewDecoder(healthW.Body).Decode(&healthBody); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	routesBefore, _ := healthBody["routes"].(float64)
	if int(routesBefore) != 1 {
		t.Errorf("before reload: expected 1 route, got %v", routesBefore)
	}

	// Reload config with an additional route.
	t.Setenv("INTEGRATION_API_KEY2", "sk-integration-test-2")
	newUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintln(w, `{"id":"r2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer newUpstream.Close()

	updatedCfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"noca/planning":  {Provider: "openai-prod", Model: "gpt-5", Timeout: 30},
			"noca/coding": {Provider: "openai-prod2", Model: "gpt-4-turbo", Timeout: 60},
		},
		Providers: map[string]Provider{
			"openai-prod": {
				Type:      "openai",
				BaseURL:   upstream.URL,
				APIKeyEnv: "INTEGRATION_API_KEY",
			},
			"openai-prod2": {
				Type:      "openai",
				BaseURL:   newUpstream.URL,
				APIKeyEnv: "INTEGRATION_API_KEY2",
			},
		},
	}
	proxy.ReloadConfig(updatedCfg)

	// Verify health shows updated route count.
	healthReq2 := httptest.NewRequest(http.MethodGet, "/health", nil)
	healthW2 := httptest.NewRecorder()
	proxy.ServeHTTP(healthW2, healthReq2)
	if healthW2.Code != http.StatusOK {
		t.Fatalf("health after reload: expected 200, got %d", healthW2.Code)
	}
	var healthBody2 map[string]any
	if err := json.NewDecoder(healthW2.Body).Decode(&healthBody2); err != nil {
		t.Fatalf("decode health after reload: %v", err)
	}
	routesAfter, _ := healthBody2["routes"].(float64)
	if int(routesAfter) != 2 {
		t.Errorf("after reload: expected 2 routes, got %v", routesAfter)
	}
	providersAfter, _ := healthBody2["providers"].(float64)
	if int(providersAfter) != 2 {
		t.Errorf("after reload: expected 2 providers, got %v", providersAfter)
	}
}

func assertIntegrationResponse(t *testing.T, response *httptest.ResponseRecorder, wantContent string) {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: body=%s", response.Code, response.Body.String())
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	choices, ok := body["choices"].([]any)
	if !ok || len(choices) == 0 {
		t.Fatal("expected non-empty choices in response")
	}
	message, ok := choices[0].(map[string]any)["message"].(map[string]any)
	if !ok {
		t.Fatal("expected message in choice")
	}
	if message["content"] != wantContent {
		t.Errorf("expected %q, got %v", wantContent, message["content"])
	}
}

func assertIntegrationProbe(t *testing.T, proxy *Proxy) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"noca/_probe","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("probe: expected 200, got %d", response.Code)
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode probe response: %v", err)
	}
	if body["model"] != "noca/_probe" {
		t.Errorf("probe: expected model=noca/_probe, got %v", body["model"])
	}
	choices, ok := body["choices"].([]any)
	if !ok || len(choices) == 0 {
		t.Fatal("probe: expected non-empty choices")
	}
	message, ok := choices[0].(map[string]any)["message"].(map[string]any)
	if !ok {
		t.Fatal("probe: expected message in choice")
	}
	if message["content"] != "pong" {
		t.Errorf("probe: expected content=pong, got %v", message["content"])
	}
}

// ─── Test 2: Config CRUD Round-trip ───────────────────────────────────────────

// TestIntegration_ConfigCRUDRoundtrip tests config CRUD operations end-to-end.
func TestIntegration_ConfigCRUDRoundtrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "router.yaml")
	cfg := loadEmptyCRUDConfig(t, cfgPath)
	t.Setenv("OPENAI_API_KEY", "sk-crud-test")
	addCRUDProviderAndRoute(t, &cfg)
	saveCRUDConfig(t, cfgPath, cfg, "SaveConfig")
	loaded := loadCRUDConfig(t, cfgPath, "LoadConfig after save")
	assertLoadedCRUDConfig(t, loaded)
	removeCRUDProviderAndRoute(t, &loaded)
	saveCRUDConfig(t, cfgPath, loaded, "SaveConfig (empty)")
	final := loadCRUDConfig(t, cfgPath, "LoadConfig (empty)")
	assertFinalEmptyCRUDConfig(t, final)
}

func loadEmptyCRUDConfig(t *testing.T, path string) Config {
	t.Helper()
	config := loadCRUDConfig(t, path, "LoadConfig on nonexistent path")
	if len(config.Routes) != 0 {
		t.Fatalf("expected 0 routes, got %d", len(config.Routes))
	}
	if len(config.Providers) != 0 {
		t.Fatalf("expected 0 providers, got %d", len(config.Providers))
	}
	return config
}

func addCRUDProviderAndRoute(t *testing.T, cfg *Config) {
	t.Helper()
	if err := cfg.AddProvider("openai-prod", "openai", "", "OPENAI_API_KEY"); err != nil {
		t.Fatalf("AddProvider: %v", err)
	}
	if _, ok := cfg.Providers["openai-prod"]; !ok {
		t.Fatal("expected provider openai-prod to exist after AddProvider")
	}

	if err := cfg.AddRoute("noca/planning", "openai-prod", "gpt-5", 120); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	r, ok := cfg.Routes["noca/planning"]
	if !ok {
		t.Fatal("expected route noca/planning to exist after AddRoute")
	}
	if r.Model != "gpt-5" {
		t.Errorf("expected model=gpt-5, got %q", r.Model)
	}
	if r.Timeout != 120 {
		t.Errorf("expected timeout=120, got %d", r.Timeout)
	}
	if r.Provider != "openai-prod" {
		t.Errorf("expected provider=openai-prod, got %q", r.Provider)
	}
}

func saveCRUDConfig(t *testing.T, path string, cfg Config, action string) {
	t.Helper()
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("%s: %v", action, err)
	}
}

func loadCRUDConfig(t *testing.T, path, action string) Config {
	t.Helper()
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return loaded
}

func assertLoadedCRUDConfig(t *testing.T, loaded Config) {
	t.Helper()
	if len(loaded.Routes) != 1 {
		t.Errorf("after save+load: expected 1 route, got %d", len(loaded.Routes))
	}
	if len(loaded.Providers) != 1 {
		t.Errorf("after save+load: expected 1 provider, got %d", len(loaded.Providers))
	}
	loadedRoute, ok := loaded.Routes["noca/planning"]
	if !ok {
		t.Fatal("after save+load: expected route noca/planning")
	}
	if loadedRoute.Model != "gpt-5" || loadedRoute.Provider != "openai-prod" || loadedRoute.Timeout != 120 {
		t.Errorf("after save+load: route mismatch: %+v", loadedRoute)
	}
	loadedProvider, ok := loaded.Providers["openai-prod"]
	if !ok {
		t.Fatal("after save+load: expected provider openai-prod")
	}
	if loadedProvider.Type != "openai" || loadedProvider.APIKeyEnv != "OPENAI_API_KEY" {
		t.Errorf("after save+load: provider mismatch: %+v", loadedProvider)
	}
}

func removeCRUDProviderAndRoute(t *testing.T, loaded *Config) {
	t.Helper()
	if err := loaded.RemoveProvider("openai-prod"); err == nil {
		t.Error("expected error when removing provider still referenced by route, got nil")
	}

	if err := loaded.RemoveRoute("noca/planning"); err != nil {
		t.Fatalf("RemoveRoute: %v", err)
	}
	if _, ok := loaded.Routes["noca/planning"]; ok {
		t.Error("expected route noca/planning to be removed")
	}

	if err := loaded.RemoveProvider("openai-prod"); err != nil {
		t.Fatalf("RemoveProvider after route removal: %v", err)
	}
	if _, ok := loaded.Providers["openai-prod"]; ok {
		t.Error("expected provider openai-prod to be removed")
	}
}

func assertFinalEmptyCRUDConfig(t *testing.T, config Config) {
	t.Helper()
	if len(config.Routes) != 0 {
		t.Errorf("final: expected 0 routes, got %d", len(config.Routes))
	}
	if len(config.Providers) != 0 {
		t.Errorf("final: expected 0 providers, got %d", len(config.Providers))
	}
}

// ─── Test 3: Probe End-to-End Flow ──────────────────────────────────────────

// probeRuntime simulates openshell sandbox exec by calling the router directly.
// When it sees "sandbox exec ... curl ... host.openshell.internal ...", it makes the
// same HTTP request to the real router proxy and returns the response as stdout.
type probeRuntime struct {
	mu         sync.Mutex
	commands   [][]string
	routerAddr string // address of the test router (e.g. "127.0.0.1:12345")
}

func (r *probeRuntime) Run(_ context.Context, args ...string) (openshell.Result, error) {
	r.mu.Lock()
	r.commands = append(r.commands, args)
	r.mu.Unlock()

	joined := strings.Join(args, " ")
	if strings.Contains(joined, "sandbox") && strings.Contains(joined, "exec") {
		return r.runSandboxProbe(args)
	}

	// Other mock commands are outside this probe test.
	return openshell.Result{Stdout: "ok"}, nil
}

func (r *probeRuntime) runSandboxProbe(args []string) (openshell.Result, error) {
	model, body := probeRequestArguments(args)
	req, err := http.NewRequest("POST", "http://"+r.routerAddr+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		return openshell.Result{Stderr: err.Error()}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if model != "" {
		req.Header.Set("X-Model-Id", model)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return openshell.Result{Stderr: err.Error()}, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	return openshell.Result{Stdout: string(respBody)}, nil
}

func probeRequestArguments(args []string) (string, string) {
	var model, body string
	for i, arg := range args {
		if arg == "-H" && i+1 < len(args) {
			name, value, found := strings.Cut(args[i+1], ":")
			if found && strings.EqualFold(strings.TrimSpace(name), "X-Model-Id") {
				model = strings.TrimSpace(value)
			}
		}
		if arg == "X-Model-Id:" && i+1 < len(args) {
			model = args[i+1]
		}
		if arg == "-d" && i+1 < len(args) {
			body = args[i+1]
		}
	}
	return model, body
}

// TestIntegration_ProbeEndToEnd tests the full probe flow:
// 1. Start a real router proxy on a random port
// 2. Configure a mock OpenShell exec runtime
// 3. The mock runtime simulates sandbox exec by calling the router directly
// 4. Verify the probe response comes back through the full chain
func TestIntegration_ProbeEndToEnd(t *testing.T) {
	// 1. Create a config with a route and a mock upstream.
	var upstreamCalled bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"id":"up","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from upstream"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	t.Setenv("PROBE_E2E_KEY", "sk-probe-test")

	cfg := Config{
		Listen: ":0", // random port
		Routes: map[string]Route{
			"noca/planning": {Provider: "p", Model: "gpt-5", Timeout: 60},
		},
		Providers: map[string]Provider{
			"p": {Type: "openai", BaseURL: upstream.URL, APIKeyEnv: "PROBE_E2E_KEY"},
		},
	}

	// 2. Start the proxy on a random port.
	proxy := NewProxy(cfg)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srv := &http.Server{Handler: proxy}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	routerAddr := ln.Addr().String()

	// 3. Create mock runtime that simulates sandbox exec → router call.
	rt := &probeRuntime{routerAddr: routerAddr}

	// 4. Test probe (noca/_probe) — should NOT hit upstream.
	upstreamCalled = false

	// Simulate what cmd/inference.go probe command does:
	// It calls openshell sandbox exec with curl to the host-local router.
	// Our mock runtime intercepts this and calls the router directly.
	result, err := rt.Run(context.Background(),
		"sandbox", "exec",
		"--name", "test-sandbox",
		"--no-tty", "--timeout", "15",
		"--",
		"curl", "-s", "--max-time", "10",
		"http://host.openshell.internal:8090/v1/chat/completions",
		"-H", "Content-Type: application/json",
		"-H", "X-Model-Id: noca/_probe",
		"-d", `{"model":"noca/_probe","messages":[{"role":"user","content":"ping"}],"max_tokens":5}`,
	)
	if err != nil {
		t.Fatalf("probe exec error: %v", err)
	}

	// 5. Verify probe response.
	response := strings.TrimSpace(result.Stdout)
	if !strings.Contains(response, "pong") {
		t.Errorf("expected 'pong' in probe response, got: %s", response)
	}
	if !strings.Contains(response, "noca/_probe") {
		t.Errorf("expected 'noca/_probe' model in response, got: %s", response)
	}

	// Probe should NOT have called the upstream.
	if upstreamCalled {
		t.Error("probe should not call upstream — it's a built-in router response")
	}

	// 6. Test routing via X-Model-Id header — should hit upstream.
	upstreamCalled = false

	result2, err := rt.Run(context.Background(),
		"sandbox", "exec",
		"--name", "test-sandbox",
		"--no-tty", "--timeout", "15",
		"--",
		"curl", "-s", "--max-time", "10",
		"http://host.openshell.internal:8090/v1/chat/completions",
		"-H", "Content-Type: application/json",
		"-H", "X-Model-Id: noca/planning",
		"-d", `{"model":"body-alias","messages":[{"role":"user","content":"hi"}],"max_tokens":5}`,
	)
	if err != nil {
		t.Fatalf("routing exec error: %v", err)
	}

	if !upstreamCalled {
		t.Error("expected upstream to be called for noca/planning route")
	}

	response2 := strings.TrimSpace(result2.Stdout)
	if !strings.Contains(response2, "from upstream") {
		t.Errorf("expected 'from upstream' in response, got: %s", response2)
	}

	// 7. Verify the mock runtime received the commands.
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.commands) != 2 {
		t.Errorf("expected 2 commands, got %d", len(rt.commands))
	}
}

// TestIntegration_ProbeWithMultiModel tests that X-Model-Id correctly
// routes different aliases to different upstreams through the same proxy.
func TestIntegration_ProbeWithMultiModel(t *testing.T) {
	var mu sync.Mutex
	var modelsReceived []string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		model, _ := payload["model"].(string)

		mu.Lock()
		modelsReceived = append(modelsReceived, model)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"mm","object":"chat.completion","model":"%s","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, model)
	}))
	defer upstream.Close()

	t.Setenv("MM_KEY", "sk-mm")

	cfg := Config{
		Listen: ":0",
		Routes: map[string]Route{
			"noca/planning": {Provider: "p", Model: "claude-opus", Timeout: 60},
			"noca/general":  {Provider: "p", Model: "nemotron", Timeout: 60},
		},
		Providers: map[string]Provider{
			"p": {Type: "openai", BaseURL: upstream.URL, APIKeyEnv: "MM_KEY"},
		},
	}

	proxy := NewProxy(cfg)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	srv := &http.Server{Handler: proxy}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	rt := &probeRuntime{routerAddr: ln.Addr().String()}

	// Request 1: planning alias → should rewrite to claude-opus.
	_, err = rt.Run(context.Background(),
		"sandbox", "exec", "--name", "sbx", "--no-tty", "--",
		"curl", "-s", "http://host.openshell.internal:8090/v1/chat/completions",
		"-H", "Content-Type: application/json",
		"-H", "X-Model-Id: noca/planning",
		"-d", `{"model":"body-alias","messages":[{"role":"user","content":"hi"}],"max_tokens":5}`,
	)
	if err != nil {
		t.Fatal(err)
	}

	// Request 2: general alias → should rewrite to nemotron.
	_, err = rt.Run(context.Background(),
		"sandbox", "exec", "--name", "sbx", "--no-tty", "--",
		"curl", "-s", "http://host.openshell.internal:8090/v1/chat/completions",
		"-H", "Content-Type: application/json",
		"-H", "X-Model-Id: noca/general",
		"-d", `{"model":"body-alias","messages":[{"role":"user","content":"hi"}],"max_tokens":5}`,
	)
	if err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()

	if len(modelsReceived) != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", len(modelsReceived))
	}
	if modelsReceived[0] != "claude-opus" {
		t.Errorf("first request: upstream got model %q, want claude-opus", modelsReceived[0])
	}
	if modelsReceived[1] != "nemotron" {
		t.Errorf("second request: upstream got model %q, want nemotron", modelsReceived[1])
	}
}
