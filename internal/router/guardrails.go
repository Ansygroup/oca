// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxGuardrailsResponseBody = 1 << 20

// checkGuardrails checks user text before any request reaches a model.
// Requests without a user message (for example, tool continuations) are outside
// the input-rail scope. Output and tool-result rails are not implemented here.
func (p *Proxy) checkGuardrails(w http.ResponseWriter, r *http.Request, payload map[string]any) bool {
	p.mu.RLock()
	cfg := p.config.Guardrails
	p.mu.RUnlock()
	if !cfg.Enabled {
		return true
	}
	input, found, err := guardrailsUserInput(r.URL.Path, payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, "guardrail_input_unsupported", err.Error())
		return false
	}
	if !found || strings.TrimSpace(input) == "" {
		return true
	}
	status, err := p.runGuardrailsCheck(r.Context(), cfg, input)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "guardrail_unavailable", "input guardrail check failed")
		return false
	}
	switch status {
	case "passed":
		return true
	case "blocked":
		writeError(w, http.StatusForbidden, "guardrail_blocked", "input blocked by guardrails")
	default: // Modified or unknown results cannot safely forward the original request.
		writeError(w, http.StatusServiceUnavailable, "guardrail_unavailable", "input guardrail check did not pass")
	}
	return false
}

func (p *Proxy) runGuardrailsCheck(parent context.Context, cfg GuardrailsConfig, input string) (string, error) {
	requestBody, err := json.Marshal(map[string]any{
		"model":      cfg.Model,
		"messages":   []map[string]string{{"role": "user", "content": input}},
		"guardrails": map[string]any{"config_id": cfg.ConfigID, "rail_types": []string{"input"}},
	})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.URL, "/")+"/v1/checks", bytes.NewReader(requestBody))
	if err != nil {
		return "", err
	}
	request.Header.Set(contentTypeHeader, jsonContentType)
	// Do not follow redirects: the user input must only be sent to the configured service.
	client := &http.Client{Transport: p.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("guardrails returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Status  string  `json:"status"`
		Content *string `json:"content"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxGuardrailsResponseBody))
	if err := decoder.Decode(&result); err != nil {
		return "", fmt.Errorf("decode guardrails response: %w", err)
	}
	if result.Status == "" || result.Content == nil {
		return "", errors.New("guardrails response is missing status or content")
	}
	if strings.EqualFold(result.Status, "passed") && *result.Content != input {
		return "", errors.New("guardrails passed status changed input content")
	}
	return strings.ToLower(result.Status), nil
}

func guardrailsUserInput(path string, payload map[string]any) (string, bool, error) {
	if path == "/v1/responses" {
		return responsesUserInput(payload["input"])
	}
	messages, ok := payload["messages"].([]any)
	if !ok {
		return "", false, errors.New("chat messages must be an array")
	}
	var inputs []string
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			return "", false, errors.New("chat message must be an object")
		}
		if msg["role"] != "user" {
			continue
		}
		input, err := userTextContent(msg["content"], "text")
		if err != nil {
			return "", false, err
		}
		inputs = append(inputs, input)
	}
	return strings.Join(inputs, "\n"), len(inputs) > 0, nil
}

func responsesUserInput(input any) (string, bool, error) {
	if text, ok := input.(string); ok {
		return text, true, nil
	}
	items, ok := input.([]any)
	if !ok {
		return "", false, errors.New("responses input must be a string or array")
	}
	var inputs []string
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return "", false, errors.New("responses input item must be an object")
		}
		if item["role"] != "user" {
			continue
		}
		text, err := userTextContent(item["content"], "input_text")
		if err != nil {
			return "", false, err
		}
		inputs = append(inputs, text)
	}
	return strings.Join(inputs, "\n"), len(inputs) > 0, nil
}

func userTextContent(content any, textType string) (string, error) {
	if text, ok := content.(string); ok {
		return text, nil
	}
	parts, ok := content.([]any)
	if !ok {
		return "", errors.New("user content must be text or text parts")
	}
	var texts []string
	for _, part := range parts {
		block, ok := part.(map[string]any)
		if !ok || block["type"] != textType {
			return "", errors.New("non-text user content is not supported by input guardrails")
		}
		text, ok := block["text"].(string)
		if !ok {
			return "", errors.New("user text part has no text")
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n"), nil
}
