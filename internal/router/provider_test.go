// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"errors"
	"testing"
)

func TestDefaultBaseURL(t *testing.T) {
	tests := []struct {
		providerType string
		want         string
	}{
		{"nvidia", "https://integrate.api.nvidia.com"},
		{"nvcf", "https://api.nvcf.nvidia.com"},
		{"openai", "https://api.openai.com"},
		{"anthropic", "https://api.anthropic.com"},
		{"local", ""},
	}

	for _, tt := range tests {
		t.Run(tt.providerType, func(t *testing.T) {
			got := DefaultBaseURL(tt.providerType)
			if got != tt.want {
				t.Errorf("DefaultBaseURL(%q) = %q, want %q", tt.providerType, got, tt.want)
			}
		})
	}
}

func TestResolveBaseURL_ExplicitOverride(t *testing.T) {
	p := Provider{
		Type:    "nvidia",
		BaseURL: "https://custom.example.com",
	}
	got, err := ResolveBaseURL(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://custom.example.com" {
		t.Errorf("got %q, want %q", got, "https://custom.example.com")
	}
}

func TestResolveBaseURL_Default(t *testing.T) {
	p := Provider{
		Type: "openai",
	}
	got, err := ResolveBaseURL(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://api.openai.com" {
		t.Errorf("got %q, want %q", got, "https://api.openai.com")
	}
}

func TestResolveBaseURL_LocalRequiresURL(t *testing.T) {
	p := Provider{
		Type: "local",
	}
	_, err := ResolveBaseURL(p)
	if err == nil {
		t.Fatal("expected error for local provider without base_url, got nil")
	}
}

func TestResolveAPIKey(t *testing.T) {
	t.Setenv("TEST_API_KEY", "sk-test-value")
	p := Provider{
		APIKeyEnv: "TEST_API_KEY",
	}
	got, err := ResolveAPIKey(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "sk-test-value" {
		t.Errorf("got %q, want %q", got, "sk-test-value")
	}
}

func TestResolveAPIKey_Missing(t *testing.T) {
	p := Provider{
		APIKeyEnv: "NOCA_NONEXISTENT_KEY_XYZ",
	}
	_, err := ResolveAPIKey(p)
	if err == nil {
		t.Fatal("expected error for missing env var, got nil")
	}
	// Verify it's the sentinel type.
	var credErr *ErrCredentialsMissing
	if !errors.As(err, &credErr) {
		t.Errorf("expected ErrCredentialsMissing, got %T", err)
	}
}

func TestResolveAPIKey_EmptyEnvVar(t *testing.T) {
	// Local providers may have no API key configured.
	p := Provider{APIKeyEnv: ""}
	key, err := ResolveAPIKey(p)
	if err != nil {
		t.Fatalf("expected no error for empty APIKeyEnv, got: %v", err)
	}
	if key != "" {
		t.Errorf("expected empty key, got %q", key)
	}
}
