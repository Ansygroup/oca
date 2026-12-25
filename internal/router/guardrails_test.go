// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGuardrailsPreflight(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set(contentTypeHeader, jsonContentType)
		_, _ = w.Write([]byte(`{"id":"r","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	var checkCalls atomic.Int32
	var checkedInput string
	guardrails := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkCalls.Add(1)
		if r.URL.Path != "/v1/checks" {
			t.Errorf("guardrails path = %q", r.URL.Path)
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Guardrails struct {
				ConfigID  string   `json:"config_id"`
				RailTypes []string `json:"rail_types"`
			} `json:"guardrails"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode check: %v", err)
		}
		if body.Model != "safety-model" || body.Guardrails.ConfigID != "noca-input" || len(body.Guardrails.RailTypes) != 1 || body.Guardrails.RailTypes[0] != "input" {
			t.Errorf("unexpected guardrails request: %+v", body)
		}
		checkedInput = body.Messages[0].Content
		status := testGuardrailsStatus(checkedInput)
		_, _ = w.Write([]byte(`{"status":"` + status + `","content":` + strconv.Quote(checkedInput) + `}`))
	}))
	defer guardrails.Close()
	proxy := NewProxy(Config{
		Routes:     map[string]Route{"alias": {Provider: "local", Model: "model", Timeout: 30}},
		Providers:  map[string]Provider{"local": {Type: "local", BaseURL: upstream.URL}},
		Guardrails: GuardrailsConfig{Enabled: true, URL: guardrails.URL, ConfigID: "noca-input", Model: "safety-model", TimeoutSeconds: 2},
	})
	cases := []struct {
		name, path, body string
		wantCode         int
		wantUpstream     int32
		wantCheck        int32
		wantInput        string
	}{
		{"chat allowed", "/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":"hello"}]}`, 200, 1, 1, "hello"},
		{"chat blocked", "/v1/chat/completions", `{"model":"alias","stream":true,"messages":[{"role":"user","content":"block me"}]}`, 403, 1, 2, "block me"},
		{"responses allowed", "/v1/responses", `{"model":"alias","input":[{"role":"user","content":[{"type":"input_text","text":"responses hello"}]}]}`, 200, 2, 3, "responses hello"},
		{"modified rejected", "/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":"modify me"}]}`, 503, 2, 4, "modify me"},
		{"multimodal rejected", "/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a"}}]}]}`, 400, 2, 4, "modify me"},
		{"probe bypass", "/v1/chat/completions", `{"model":"noca/_probe","messages":[]}`, 200, 2, 4, "modify me"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response := postJSON(proxy, tc.path, tc.body)
			if response.Code != tc.wantCode || upstreamCalls.Load() != tc.wantUpstream || checkCalls.Load() != tc.wantCheck || checkedInput != tc.wantInput {
				t.Fatalf("code=%d upstream=%d checks=%d input=%q body=%s", response.Code, upstreamCalls.Load(), checkCalls.Load(), checkedInput, response.Body.String())
			}
		})
	}
}

func testGuardrailsStatus(input string) string {
	if strings.Contains(input, "block") {
		return "blocked"
	}
	if strings.Contains(input, "modify") {
		return "modified"
	}
	return "passed"
}

func TestGuardrailsFailsClosed(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
	defer upstream.Close()
	for _, response := range []string{`{"status":"unknown","content":"hello"}`, `{"status":"passed"}`, `{"status":"passed","content":"different"}`, `not json`} {
		guardrails := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(response)) }))
		proxy := NewProxy(Config{
			Routes:     map[string]Route{"alias": {Provider: "local", Model: "model", Timeout: 30}},
			Providers:  map[string]Provider{"local": {Type: "local", BaseURL: upstream.URL}},
			Guardrails: GuardrailsConfig{Enabled: true, URL: guardrails.URL, ConfigID: "input", Model: "safety", TimeoutSeconds: 1},
		})
		got := postJSON(proxy, "/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":"hello"}]}`)
		if got.Code != http.StatusServiceUnavailable || upstreamCalls.Load() != 0 {
			t.Fatalf("response=%q code=%d upstream=%d", response, got.Code, upstreamCalls.Load())
		}
		guardrails.Close()
	}
}

func TestGuardrailsUnavailableFailsClosed(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
	defer upstream.Close()
	guardrails := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := guardrails.URL
	guardrails.Close()
	proxy := NewProxy(Config{
		Routes:     map[string]Route{"alias": {Provider: "local", Model: "model", Timeout: 30}},
		Providers:  map[string]Provider{"local": {Type: "local", BaseURL: upstream.URL}},
		Guardrails: GuardrailsConfig{Enabled: true, URL: url, ConfigID: "input", Model: "safety", TimeoutSeconds: 1},
	})
	got := postJSON(proxy, "/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":"hello"}]}`)
	if got.Code != http.StatusServiceUnavailable || upstreamCalls.Load() != 0 {
		t.Fatalf("code=%d upstream=%d", got.Code, upstreamCalls.Load())
	}
}

func TestGuardrailsDoesNotFollowRedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls.Add(1) }))
	defer target.Close()
	guardrails := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer guardrails.Close()
	proxy := NewProxy(Config{
		Routes:     map[string]Route{"alias": {Provider: "local", Model: "model", Timeout: 30}},
		Providers:  map[string]Provider{"local": {Type: "local", BaseURL: target.URL}},
		Guardrails: GuardrailsConfig{Enabled: true, URL: guardrails.URL, ConfigID: "input", Model: "safety", TimeoutSeconds: 1},
	})
	got := postJSON(proxy, "/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":"hello"}]}`)
	if got.Code != http.StatusServiceUnavailable || targetCalls.Load() != 0 {
		t.Fatalf("code=%d redirected/upstream calls=%d", got.Code, targetCalls.Load())
	}
}

func TestGuardrailsUserInputIncludesHistory(t *testing.T) {
	chat, found, err := guardrailsUserInput("/v1/chat/completions", map[string]any{
		"messages": []any{
			map[string]any{"role": "user", "content": "first user request"},
			map[string]any{"role": "assistant", "content": "answer"},
			map[string]any{"role": "user", "content": "second user request"},
		},
	})
	if err != nil || !found || chat != "first user request\nsecond user request" {
		t.Fatalf("chat input = %q, found = %t, err = %v", chat, found, err)
	}
	responses, found, err := guardrailsUserInput("/v1/responses", map[string]any{
		"input": []any{
			map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "first"}}},
			map[string]any{"type": "function_call_output", "output": "tool result"},
			map[string]any{"role": "user", "content": "second"},
		},
	})
	if err != nil || !found || responses != "first\nsecond" {
		t.Fatalf("responses input = %q, found = %t, err = %v", responses, found, err)
	}
}

func TestGuardrailsConfigValidation(t *testing.T) {
	cfg := emptyConfig()
	cfg.Guardrails = GuardrailsConfig{Enabled: true, URL: "http://127.0.0.1:8000", ConfigID: "input", Model: "safety"}
	cfg.applyDefaults()
	if cfg.Guardrails.TimeoutSeconds != 5 || cfg.Validate() != nil {
		t.Fatalf("defaulted guardrails = %+v, validation = %v", cfg.Guardrails, cfg.Validate())
	}
	cfg.Guardrails.URL = "file:///tmp/unsafe"
	if cfg.Validate() == nil {
		t.Fatal("expected invalid URL to fail validation")
	}
}
