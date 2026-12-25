// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

// ─── Task 2: LoadConfig, SaveConfig, Validate ────────────────────────────────

func TestLoadConfig_MissingFile(t *testing.T) {
	cfg, err := LoadConfig("/tmp/noca-router-nonexistent-config.yaml")
	if err != nil {
		t.Fatalf("expected no error for missing file, got: %v", err)
	}
	if cfg.Listen != "127.0.0.1:8090" {
		t.Errorf("expected default listen 127.0.0.1:8090, got %q", cfg.Listen)
	}
}

func TestLoadConfig_ValidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router.yaml")

	content := `listen: "127.0.0.1:8090"
routes:
  gpt4:
    provider: openai-prod
    model: gpt-4
    timeout: 30
providers:
  openai-prod:
    type: openai
    api_key_env: OPENAI_API_KEY
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Listen != "127.0.0.1:8090" {
		t.Errorf("expected listen 127.0.0.1:8090, got %q", cfg.Listen)
	}
	if r, ok := cfg.Routes["gpt4"]; !ok {
		t.Error("expected route gpt4")
	} else {
		if r.Provider != "openai-prod" {
			t.Errorf("expected provider openai-prod, got %q", r.Provider)
		}
		if r.Model != "gpt-4" {
			t.Errorf("expected model gpt-4, got %q", r.Model)
		}
		if r.Timeout != 30 {
			t.Errorf("expected timeout 30, got %d", r.Timeout)
		}
	}
	if p, ok := cfg.Providers["openai-prod"]; !ok {
		t.Error("expected provider openai-prod")
	} else {
		if p.Type != "openai" {
			t.Errorf("expected type openai, got %q", p.Type)
		}
	}
}

func TestLoadConfig_DefaultTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router.yaml")

	content := `listen: "127.0.0.1:8090"
routes:
  myroute:
    provider: local-llm
    model: llama3
providers:
  local-llm:
    type: local
    base_url: http://localhost:11434
    api_key_env: ""
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r, ok := cfg.Routes["myroute"]
	if !ok {
		t.Fatal("expected route myroute")
	}
	if r.Timeout != 60 {
		t.Errorf("expected default timeout 60, got %d", r.Timeout)
	}
	if r.Capability != CapabilityChat {
		t.Errorf("expected default capability chat, got %q", r.Capability)
	}
}

func TestLoadConfig_ParserRoute(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router.yaml")

	content := `listen: "127.0.0.1:8090"
routes:
  noca/parser:
    provider: parser
    model: omni-parser
    capability: parser
    timeout: 30
providers:
  parser:
    type: local
    base_url: https://parser.example.invalid/v1
    api_key_env: PARSER_API_KEY
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid parser config, got %v", err)
	}
	route := cfg.Routes["noca/parser"]
	if route.Capability != CapabilityParser {
		t.Fatalf("parser route = %#v, want parser capability", route)
	}
}

func TestSaveConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router.yaml")

	original := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"chat": {Provider: "local-nim", Model: "llama3", Timeout: 45},
		},
		Providers: map[string]Provider{
			"local-nim": {Type: "local", BaseURL: "http://127.0.0.1:8000/v1", APIKeyEnv: "LOCAL_API_KEY"},
		},
	}

	if err := SaveConfig(path, original); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig after save failed: %v", err)
	}
	if loaded.Listen != original.Listen {
		t.Errorf("listen mismatch: got %q want %q", loaded.Listen, original.Listen)
	}
	r, ok := loaded.Routes["chat"]
	if !ok {
		t.Fatal("expected route chat")
	}
	if r.Provider != "local-nim" || r.Model != "llama3" || r.Timeout != 45 {
		t.Errorf("route mismatch: %+v", r)
	}
	p, ok := loaded.Providers["local-nim"]
	if !ok {
		t.Fatal("expected provider local-nim")
	}
	if p.Type != "local" || p.APIKeyEnv != "LOCAL_API_KEY" {
		t.Errorf("provider mismatch: %+v", p)
	}
}

func TestValidate_Valid(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"chat": {Provider: "openai-prod", Model: "gpt-4", Timeout: 60},
		},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("expected valid config, got error: %v", err)
	}
}

func TestValidate_RouteReferencesUnknownProvider(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"chat": {Provider: "ghost-provider", Model: "gpt-4", Timeout: 60},
		},
		Providers: map[string]Provider{},
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for unknown provider reference, got nil")
	}
}

func TestValidate_LocalProviderRequiresBaseURL(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"local-chat": {Provider: "local-llm", Model: "llama3", Timeout: 60},
		},
		Providers: map[string]Provider{
			"local-llm": {Type: "local", BaseURL: "", APIKeyEnv: ""},
		},
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for local provider without base_url, got nil")
	}
}

// ─── Task 3: AddRoute, RemoveRoute, AddProvider, RemoveProvider ───────────────

func TestAddRoute_Success(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.AddRoute("chat", "openai-prod", "gpt-4", 30); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r, ok := cfg.Routes["chat"]
	if !ok {
		t.Fatal("expected route chat to be added")
	}
	if r.Provider != "openai-prod" || r.Model != "gpt-4" || r.Timeout != 30 {
		t.Errorf("route values mismatch: %+v", r)
	}
}

func TestAddRoute_UnknownProvider(t *testing.T) {
	cfg := Config{
		Listen:    "127.0.0.1:8090",
		Routes:    map[string]Route{},
		Providers: map[string]Provider{},
	}
	if err := cfg.AddRoute("chat", "ghost", "gpt-4", 30); err == nil {
		t.Error("expected error for unknown provider, got nil")
	}
}

func TestAddRoute_DefaultTimeout(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.AddRoute("chat", "openai-prod", "gpt-4", 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Routes["chat"].Timeout != 60 {
		t.Errorf("expected default timeout 60, got %d", cfg.Routes["chat"].Timeout)
	}
}

func TestAddRouteWithOptions_Parser(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{},
		Providers: map[string]Provider{
			"parser": {Type: "local", BaseURL: "https://parser.example.invalid/v1", APIKeyEnv: "PARSER_API_KEY"},
		},
	}
	err := cfg.AddRouteWithOptions(
		"noca/parser",
		"parser",
		"omni-parser",
		CapabilityParser,
		30,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	route := cfg.Routes["noca/parser"]
	if route.Capability != CapabilityParser {
		t.Fatalf("parser route = %#v, want parser capability", route)
	}
}

func TestRemoveRoute_Success(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"chat": {Provider: "openai-prod", Model: "gpt-4", Timeout: 60},
		},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.RemoveRoute("chat"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := cfg.Routes["chat"]; ok {
		t.Error("expected route chat to be removed")
	}
}

func TestRemoveRoute_NotFound(t *testing.T) {
	cfg := Config{
		Listen:    "127.0.0.1:8090",
		Routes:    map[string]Route{},
		Providers: map[string]Provider{},
	}
	if err := cfg.RemoveRoute("nonexistent"); err == nil {
		t.Error("expected error for missing route, got nil")
	}
}

func TestAddProvider_Success(t *testing.T) {
	cfg := Config{
		Listen:    "127.0.0.1:8090",
		Routes:    map[string]Route{},
		Providers: map[string]Provider{},
	}
	if err := cfg.AddProvider("openai-prod", "openai", "", "OPENAI_API_KEY"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	p, ok := cfg.Providers["openai-prod"]
	if !ok {
		t.Fatal("expected provider openai-prod to be added")
	}
	if p.Type != "openai" || p.APIKeyEnv != "OPENAI_API_KEY" {
		t.Errorf("provider values mismatch: %+v", p)
	}
}

func TestAddProvider_InvalidType(t *testing.T) {
	cfg := Config{
		Listen:    "127.0.0.1:8090",
		Routes:    map[string]Route{},
		Providers: map[string]Provider{},
	}
	if err := cfg.AddProvider("mystery", "unknown-type", "", "KEY"); err == nil {
		t.Error("expected error for invalid provider type, got nil")
	}
}

func TestAddProvider_AlreadyExists(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.AddProvider("openai-prod", "openai", "", "OPENAI_API_KEY"); err == nil {
		t.Error("expected error for duplicate provider, got nil")
	}
}

func TestRemoveProvider_Success(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.RemoveProvider("openai-prod"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := cfg.Providers["openai-prod"]; ok {
		t.Error("expected provider openai-prod to be removed")
	}
}

func TestRemoveProvider_StillReferenced(t *testing.T) {
	cfg := Config{
		Listen: "127.0.0.1:8090",
		Routes: map[string]Route{
			"chat": {Provider: "openai-prod", Model: "gpt-4", Timeout: 60},
		},
		Providers: map[string]Provider{
			"openai-prod": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
	}
	if err := cfg.RemoveProvider("openai-prod"); err == nil {
		t.Error("expected error when provider is still referenced by a route, got nil")
	}
}

func TestRemoveProvider_NotFound(t *testing.T) {
	cfg := Config{
		Listen:    "127.0.0.1:8090",
		Routes:    map[string]Route{},
		Providers: map[string]Provider{},
	}
	if err := cfg.RemoveProvider("nonexistent"); err == nil {
		t.Error("expected error for missing provider, got nil")
	}
}

func TestDefaultPublicURL(t *testing.T) {
	tests := []struct {
		listen string
		want   string
	}{
		{"127.0.0.1:8090", "http://host.openshell.internal:8090/v1"},
		{"127.0.0.1:8090", "http://host.openshell.internal:8090/v1"},
		{"0.0.0.0:8090", "http://host.openshell.internal:8090/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.listen, func(t *testing.T) {
			got := defaultPublicURL(tt.listen)
			if got != tt.want {
				t.Errorf("defaultPublicURL(%q) = %q, want %q", tt.listen, got, tt.want)
			}
		})
	}
}

func TestLoadConfig_DefaultPublicURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router.yaml")
	content := []byte("listen: \"127.0.0.1:8090\"\nroutes: {}\nproviders: {}\n")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "http://host.openshell.internal:8090/v1" {
		t.Errorf("PublicURL = %q, want auto-derived default", cfg.PublicURL)
	}
}

func TestFixedRouterEndpointRejectsOverrides(t *testing.T) {
	for _, content := range []string{
		"listen: ':8090'\n",
		"listen: '0.0.0.0:8090'\n",
		"listen: '[::]:8090'\n",
		"listen: '192.0.2.1:8090'\n",
		"listen: 'localhost:8090'\n",
		"listen: ':9000'\n",
		"listen: ':0'\n",
		"public_url: http://custom:8090/v1\n",
		"public_url: https://host.openshell.internal:8090/v1\n",
	} {
		t.Run(content, func(t *testing.T) {
			assertEndpointConfigRejected(t, content)
		})
	}
}

func assertEndpointConfigRejected(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "router.yaml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("conflicting endpoint accepted")
	}
	var cfg Config
	if err := yaml.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("conflicting endpoint validated")
	}
	if err := SaveConfig(path, cfg); err == nil {
		t.Fatal("conflicting endpoint saved")
	}
}

func TestUpdateProvider_Success(t *testing.T) {
	cfg := Config{
		Providers: map[string]Provider{
			"p": {Type: "openai", BaseURL: "https://old.com", APIKeyEnv: "OLD_KEY"},
		},
	}

	// Update only base URL — other fields unchanged.
	if err := cfg.UpdateProvider("p", "", "https://new.com", ""); err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers["p"]
	if p.BaseURL != "https://new.com" {
		t.Errorf("BaseURL = %q, want https://new.com", p.BaseURL)
	}
	if p.Type != "openai" {
		t.Errorf("Type = %q, want openai (unchanged)", p.Type)
	}
	if p.APIKeyEnv != "OLD_KEY" {
		t.Errorf("APIKeyEnv = %q, want OLD_KEY (unchanged)", p.APIKeyEnv)
	}
}

func TestUpdateProvider_AllFields(t *testing.T) {
	cfg := Config{
		Providers: map[string]Provider{
			"p": {Type: "openai", BaseURL: "https://old.com", APIKeyEnv: "OLD_KEY"},
		},
	}

	if err := cfg.UpdateProvider("p", "local", "https://local.example.invalid", "LOCAL_KEY"); err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers["p"]
	if p.Type != "local" || p.BaseURL != "https://local.example.invalid" || p.APIKeyEnv != "LOCAL_KEY" {
		t.Errorf("got %+v", p)
	}
}

func TestUpdateProvider_NotFound(t *testing.T) {
	cfg := Config{Providers: map[string]Provider{}}
	err := cfg.UpdateProvider("nope", "", "https://x.com", "")
	if err == nil {
		t.Fatal("expected error for nonexistent provider")
	}
}

func TestUpdateProvider_InvalidType(t *testing.T) {
	cfg := Config{
		Providers: map[string]Provider{
			"p": {Type: "openai", APIKeyEnv: "K"},
		},
	}
	err := cfg.UpdateProvider("p", "invalid-type", "", "")
	if err == nil {
		t.Fatal("expected error for invalid type")
	}
	// Original should be unchanged.
	if cfg.Providers["p"].Type != "openai" {
		t.Error("type should not have changed on error")
	}
}

func TestValidate_UnknownProviderType(t *testing.T) {
	cfg := Config{
		Routes:    map[string]Route{},
		Providers: map[string]Provider{"p": {Type: "typo-nvidia", APIKeyEnv: "K"}},
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for unknown provider type, got nil")
	}
}

func TestValidate_NegativeTimeout(t *testing.T) {
	cfg := Config{
		Routes: map[string]Route{
			"a": {Provider: "p", Model: "m", Timeout: -5},
		},
		Providers: map[string]Provider{"p": {Type: "openai", APIKeyEnv: "K"}},
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for negative timeout, got nil")
	}
}

func TestValidate_ZeroTimeoutIsValid(t *testing.T) {
	cfg := Config{
		Routes: map[string]Route{
			"a": {Provider: "p", Model: "m", Timeout: 0},
		},
		Providers: map[string]Provider{"p": {Type: "openai", APIKeyEnv: "K"}},
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("timeout 0 should be valid (uses default), got: %v", err)
	}
}
