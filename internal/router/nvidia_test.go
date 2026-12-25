// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const nvidiaTestModel = "minimaxai/minimax-m3.1-flash"

type nvidiaTransport func(*http.Request) (*http.Response, error)

func (f nvidiaTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNVIDIADefaultRouting(t *testing.T) {
	t.Setenv("NVIDIA_API_KEY", "test-nvidia-key")
	p := NewProxy(Config{Providers: map[string]Provider{"nv": {Type: "nvidia", APIKeyEnv: "NVIDIA_API_KEY"}}, Routes: map[string]Route{"test/chat": {Provider: "nv", Model: nvidiaTestModel, Timeout: 30}}})
	p.client.Transport = nvidiaTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://integrate.api.nvidia.com/v1/chat/completions" {
			t.Errorf("unexpected upstream URL: %s", r.URL)
		}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-nvidia-key" {
			t.Error("upstream method or credentials incorrect")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["model"] != nvidiaTestModel {
			t.Errorf("model not rewritten: %v", body["model"])
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))}, nil
	})
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"test/chat","messages":[{"role":"user","content":"hello"}]}`))
	req.Header.Set("Authorization", "Bearer downstream-placeholder")
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	assertIntegrationResponse(t, w, "ok")
}

// Opt in with NOCA_NVIDIA_LIVE=1 and NVIDIA_API_KEY. No explicit base URL:
// this verifies the shipped default against NVIDIA through a real HTTP router.
func TestNVIDIALiveRouter(t *testing.T) {
	if os.Getenv("NOCA_NVIDIA_LIVE") != "1" {
		t.Skip("set NOCA_NVIDIA_LIVE=1 to call NVIDIA")
	}
	if os.Getenv("NVIDIA_API_KEY") == "" {
		t.Fatal("NVIDIA_API_KEY is required")
	}
	model := os.Getenv("NOCA_NVIDIA_LIVE_MODEL")
	if model == "" {
		model = nvidiaTestModel
	}
	t.Logf("Testing NVIDIA model %s", model)
	p := NewProxy(Config{Providers: map[string]Provider{"nv": {Type: "nvidia", APIKeyEnv: "NVIDIA_API_KEY"}}, Routes: map[string]Route{"test/chat": {Provider: "nv", Model: model, Timeout: 60}}})
	server := httptest.NewServer(p)
	defer server.Close()
	client := &http.Client{Timeout: 75 * time.Second}
	for _, stream := range []bool{false, true} {
		name := "chat"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"model": "test/chat", "messages": []map[string]string{{"role": "user", "content": "Reply with exactly ROUTER_OK."}}, "max_tokens": 1024, "stream": stream, "chat_template_kwargs": map[string]any{"thinking": false}})
			if err != nil {
				t.Fatal(err)
			}
			data, header := postNVIDIAChat(t, client, server.URL, string(body))
			if stream {
				assertNVIDIAStream(t, data, header)
			} else {
				assertNVIDIACompletion(t, data)
			}
		})
	}
	t.Run("tool_call", func(t *testing.T) {
		body := `{"model":"test/chat","messages":[{"role":"user","content":"Call report_result with value ROUTER_OK."}],"tools":[{"type":"function","function":{"name":"report_result","description":"Report the result","parameters":{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}}}],"tool_choice":{"type":"function","function":{"name":"report_result"}},"max_tokens":1024,"chat_template_kwargs":{"thinking":false}}`
		data, _ := postNVIDIAChat(t, client, server.URL, body)
		assertNVIDIAToolCall(t, data)
	})
}

func postNVIDIAChat(t *testing.T, client *http.Client, baseURL, body string) ([]byte, http.Header) {
	t.Helper()
	resp, err := client.Post(baseURL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upstream status %d: %s", resp.StatusCode, data)
	}
	return data, resp.Header
}

func assertNVIDIAStream(t *testing.T, data []byte, header http.Header) {
	t.Helper()
	if !strings.Contains(header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected SSE content type, got %q", header.Get("Content-Type"))
	}
	var content strings.Builder
	done := false
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			done = true
			continue
		}
		var chunk struct {
			Choices []struct{ Delta struct{ Content string } }
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatal(err)
		}
		for _, choice := range chunk.Choices {
			content.WriteString(choice.Delta.Content)
		}
	}
	if !done || !strings.Contains(content.String(), "ROUTER_OK") {
		t.Fatalf("incomplete SSE response: %s", data)
	}
}

func assertNVIDIACompletion(t *testing.T, data []byte) {
	t.Helper()
	var result struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Choices) == 0 || !strings.Contains(result.Choices[0].Message.Content, "ROUTER_OK") {
		t.Fatalf("unexpected completion: %s", data)
	}
}

func assertNVIDIAToolCall(t *testing.T, data []byte) {
	t.Helper()
	var result struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					Function struct {
						Name      string
						Arguments string
					}
				} `json:"tool_calls"`
			}
		}
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Choices) == 0 || len(result.Choices[0].Message.ToolCalls) == 0 {
		t.Fatalf("missing tool call: %s", data)
	}
	call := result.Choices[0].Message.ToolCalls[0].Function
	var args map[string]string
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		t.Fatal(err)
	}
	if call.Name != "report_result" || args["value"] != "ROUTER_OK" {
		t.Fatalf("unexpected tool call: %s", data)
	}
}
