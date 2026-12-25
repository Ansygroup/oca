// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"ansy/oca/internal/router"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/vm"
)

// These tests pin every JSON shape the operator TUI (internal/tui/state)
// decodes during its 5-second lifecycle refresh and during create/test
// operations. Keep the local decode shapes in sync with the real ones in
// internal/tui/state/cli_backend.go and cli_inference.go.

func TestSandboxListJSONMatchesTUIShape(t *testing.T) {
	now := time.Date(2026, 5, 20, 10, 0, 0, 0, time.UTC)
	view := sandbox.View{Record: sandbox.Record{
		ID:               "sbx-a",
		State:            "ready",
		SandboxPackage:   "noca-ubuntu-24.04",
		OpenShellVersion: "v1",
		AgentRuntime:     "codex",
		ParserEnabled:    true,
		Lite:             true,
		LinkedVM:         "vm-1",
		LinkedAt:         now,
		CreatedAt:        now,
		UpdatedAt:        now,
		LastRefreshAt:    now,
	}}
	payload := encode(t, newSandboxListJSON([]sandbox.View{view}))

	var decoded struct {
		Sandboxes []struct {
			ID               string    `json:"id"`
			Name             string    `json:"name"`
			State            string    `json:"state"`
			Interface        string    `json:"interface"`
			Image            string    `json:"image"`
			Region           string    `json:"region"`
			Gateway          string    `json:"gateway"`
			SandboxPackage   string    `json:"sandbox_package"`
			OpenShellVersion string    `json:"openshell_version"`
			AgentVersion     string    `json:"agent_version"`
			ParserEnabled    bool      `json:"parser_enabled"`
			Agent            string    `json:"agent"`
			LastError        string    `json:"last_error"`
			VCPUs            int       `json:"vcpus"`
			RAMGi            int       `json:"ram_gib"`
			DiskGi           int       `json:"disk_gib"`
			BridgePort       int       `json:"bridge_port"`
			StateEntered     time.Time `json:"state_entered"`
			LastRefreshAt    time.Time `json:"last_refresh_at"`
		} `json:"sandboxes"`
		Bindings []struct {
			SandboxID string `json:"sandbox_id"`
			VMID      string `json:"vm_id"`
		} `json:"bindings"`
	}
	mustDecode(t, payload, &decoded)

	if len(decoded.Sandboxes) != 1 || decoded.Sandboxes[0].ID != "sbx-a" || decoded.Sandboxes[0].SandboxPackage != "noca-ubuntu-24.04" {
		t.Fatalf("sandbox row = %#v", decoded.Sandboxes)
	}
	if !decoded.Sandboxes[0].ParserEnabled || decoded.Sandboxes[0].Agent != "codex" {
		t.Fatalf("sandbox parser/agent = parser:%t agent:%q, want parser:true agent:codex", decoded.Sandboxes[0].ParserEnabled, decoded.Sandboxes[0].Agent)
	}
	if decoded.Sandboxes[0].Interface != "lite" {
		t.Fatalf("sandbox interface = %q, want lite", decoded.Sandboxes[0].Interface)
	}
	if got := decoded.Sandboxes[0]; got.Name != "sbx-a" || got.Image != "noca-ubuntu-24.04" || got.Region != "local" || got.Gateway != "openshell" || got.AgentVersion != "v1" {
		t.Fatalf("sandbox detail strings = %#v", got)
	}
	if got := decoded.Sandboxes[0]; got.VCPUs != 8 || got.RAMGi != 16 || got.DiskGi != 80 || got.BridgePort != 8765 {
		t.Fatalf("sandbox resource defaults = %#v", got)
	}
	if !decoded.Sandboxes[0].StateEntered.Equal(now) {
		t.Fatalf("state_entered = %v, want %v", decoded.Sandboxes[0].StateEntered, now)
	}
	if len(decoded.Bindings) != 1 || decoded.Bindings[0].SandboxID != "sbx-a" || decoded.Bindings[0].VMID != "vm-1" {
		t.Fatalf("binding row = %#v", decoded.Bindings)
	}
}

func TestSandboxJSONDefaultsInterfaceToRegular(t *testing.T) {
	view := sandbox.View{Record: sandbox.Record{ID: "sbx-regular"}}
	var decoded struct {
		Sandbox struct {
			Interface string `json:"interface"`
		} `json:"sandbox"`
	}
	mustDecode(t, encode(t, newSandboxCreateJSON(view)), &decoded)
	if decoded.Sandbox.Interface != "regular" {
		t.Fatalf("sandbox interface = %q, want regular", decoded.Sandbox.Interface)
	}
}

func TestSandboxListJSONBindingSinceUsesLinkedAt(t *testing.T) {
	linkTime := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	editTime := time.Date(2026, 5, 20, 10, 0, 0, 0, time.UTC)
	view := sandbox.View{Record: sandbox.Record{
		ID:            "sbx-a",
		LinkedVM:      "vm-1",
		LinkedAt:      linkTime,
		UpdatedAt:     editTime,
		LastRefreshAt: editTime,
	}}

	var decoded struct {
		Bindings []struct {
			Since time.Time `json:"since"`
		} `json:"bindings"`
	}
	mustDecode(t, encode(t, newSandboxListJSON([]sandbox.View{view})), &decoded)
	if len(decoded.Bindings) != 1 {
		t.Fatalf("bindings = %#v", decoded.Bindings)
	}
	if !decoded.Bindings[0].Since.Equal(linkTime) {
		t.Fatalf("binding since = %v, want linked_at %v (not metadata refresh times)", decoded.Bindings[0].Since, linkTime)
	}
}

func TestSandboxListJSONOmitsBindingSinceWithoutLinkedAt(t *testing.T) {
	view := sandbox.View{Record: sandbox.Record{
		ID:       "sbx-a",
		LinkedVM: "vm-1",
	}}

	var decoded struct {
		Bindings []map[string]any `json:"bindings"`
	}
	mustDecode(t, encode(t, newSandboxListJSON([]sandbox.View{view})), &decoded)
	if len(decoded.Bindings) != 1 {
		t.Fatalf("bindings = %#v", decoded.Bindings)
	}
	if _, ok := decoded.Bindings[0]["since"]; ok {
		t.Fatalf("binding included since without linked_at: %#v", decoded.Bindings[0])
	}
}

func TestSandboxCreateAndDestroyJSON(t *testing.T) {
	view := sandbox.View{Record: sandbox.Record{ID: "sbx-1", State: "ready"}}
	var created struct {
		Sandbox struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"sandbox"`
	}
	mustDecode(t, encode(t, newSandboxCreateJSON(view)), &created)
	if created.Sandbox.ID != "sbx-1" || created.Sandbox.State != "ready" {
		t.Fatalf("create payload = %#v", created)
	}

	var destroyed struct {
		Sandbox struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"sandbox"`
	}
	mustDecode(t, encode(t, newSandboxDestroyJSON("sbx-2")), &destroyed)
	if destroyed.Sandbox.ID != "sbx-2" || destroyed.Sandbox.State != "destroyed" {
		t.Fatalf("destroy payload = %#v", destroyed)
	}
}

func TestVMListAndActionJSON(t *testing.T) {
	record := vm.Record{
		ID: "vm-1", Kind: vm.KindMultipass, DisplayName: "alpha",
		Address: "10.0.0.1", Port: 22, Username: "ubuntu",
		Status: vm.StatusReady, OS: "ubuntu",
	}
	var list struct {
		VMs []struct {
			ID, Kind, DisplayName, Address, Username, OS, Status string
			Port                                                 int
		} `json:"vms"`
	}
	mustDecode(t, encode(t, newVMListJSON([]vm.Record{record}, nil)), &list)
	if len(list.VMs) != 1 || list.VMs[0].ID != "vm-1" || list.VMs[0].Status != "ready" {
		t.Fatalf("vm list = %#v", list)
	}

	var action struct {
		VM struct {
			ID, Status string
		} `json:"vm"`
	}
	mustDecode(t, encode(t, newVMActionJSON(record)), &action)
	if action.VM.ID != "vm-1" || action.VM.Status != "ready" {
		t.Fatalf("vm action = %#v", action)
	}
}

func TestVMTestJSON(t *testing.T) {
	ok := decodeVMTest(t, newVMTestJSON(nil))
	if !ok.OK || ok.Error != "" {
		t.Fatalf("ok payload = %#v", ok)
	}
	fail := decodeVMTest(t, newVMTestJSON(errors.New("ssh refused")))
	if fail.OK || fail.Error != "ssh refused" {
		t.Fatalf("fail payload = %#v", fail)
	}
}

func TestRouterStatusJSONIncludesEmptyTelemetryCollections(t *testing.T) {
	payload := encode(t, newRouterStatusJSON(router.StatusInfo{
		Healthy: true, PID: 4242, ListenAddr: "127.0.0.1:8090", RouteCount: 2, Providers: 1, Uptime: "1m",
	}))

	var decoded struct {
		Healthy       bool                       `json:"healthy"`
		ListenAddr    string                     `json:"listen"`
		RouteCount    int                        `json:"routes"`
		Metrics       []any                      `json:"metrics"`
		Recent        []any                      `json:"recent"`
		ProviderStats map[string]json.RawMessage `json:"provider_stats"`
		RouteMetrics  map[string]json.RawMessage `json:"route_metrics"`
	}
	mustDecode(t, payload, &decoded)
	if !decoded.Healthy || decoded.ListenAddr != "127.0.0.1:8090" || decoded.RouteCount != 2 {
		t.Fatalf("status base fields = %#v", decoded)
	}
	if decoded.Metrics == nil || decoded.Recent == nil || decoded.ProviderStats == nil || decoded.RouteMetrics == nil {
		t.Fatalf("status telemetry collections must be non-nil for TUI decode: %#v", decoded)
	}
}

func TestRouterStatusJSONPopulatesTelemetry(t *testing.T) {
	payload := encode(t, newRouterStatusJSON(router.StatusInfo{
		Healthy: true, ListenAddr: "127.0.0.1:8090",
		Recent:        []router.RecentRequest{{Alias: "noca/planning", Model: "m", LatMS: 12, Status: "ok"}},
		RouteMetrics:  map[string][]router.MetricSample{"noca/planning": {{ReqS: 2, P50MS: 100}}},
		ProviderStats: map[string]router.ProviderStat{"p1": {ReqS: 1.5}},
	}))

	var decoded struct {
		Recent []struct {
			Alias  string `json:"alias"`
			Status string `json:"status"`
		} `json:"recent"`
		RouteMetrics  map[string][]json.RawMessage `json:"route_metrics"`
		ProviderStats map[string]json.RawMessage   `json:"provider_stats"`
	}
	mustDecode(t, payload, &decoded)
	if len(decoded.Recent) != 1 || decoded.Recent[0].Alias != "noca/planning" || decoded.Recent[0].Status != "ok" {
		t.Fatalf("recent not populated: %#v", decoded.Recent)
	}
	if len(decoded.RouteMetrics["noca/planning"]) != 1 {
		t.Fatalf("route_metrics not populated: %#v", decoded.RouteMetrics)
	}
	if _, ok := decoded.ProviderStats["p1"]; !ok {
		t.Fatalf("provider_stats not populated: %#v", decoded.ProviderStats)
	}
}

func TestRouteAndProviderListJSON(t *testing.T) {
	cfg := router.Config{
		Routes: map[string]router.Route{"noca/cua": {Provider: "nvidia", Model: "m1", Timeout: 60}},
		Providers: map[string]router.Provider{
			"nvidia":       {Type: "nvidia", BaseURL: "https://x", APIKeyEnv: "MISSING_API_KEY"},
			"nvidia-empty": {Type: "nvidia"},
		},
	}
	t.Setenv("MISSING_API_KEY", "")

	var routes struct {
		Routes []struct {
			Alias    string `json:"alias"`
			Provider string `json:"provider"`
			Model    string `json:"model"`
			Timeout  int    `json:"timeout"`
		} `json:"routes"`
	}
	mustDecode(t, encode(t, newRouteListJSON(cfg)), &routes)
	if len(routes.Routes) != 1 || routes.Routes[0].Alias != "noca/cua" || routes.Routes[0].Provider != "nvidia" {
		t.Fatalf("routes = %#v", routes)
	}

	var providers struct {
		Providers []struct {
			Name     string   `json:"name"`
			Type     string   `json:"type"`
			Endpoint *string  `json:"endpoint,omitempty"`
			KeyLabel string   `json:"key_label"`
			Status   string   `json:"status"`
			Models   []string `json:"models"`
		} `json:"providers"`
	}
	mustDecode(t, encode(t, newProviderListJSON(cfg)), &providers)
	if len(providers.Providers) != 2 {
		t.Fatalf("providers = %#v", providers)
	}
	type providerJSON struct {
		Name     string   `json:"name"`
		Type     string   `json:"type"`
		Endpoint *string  `json:"endpoint,omitempty"`
		KeyLabel string   `json:"key_label"`
		Status   string   `json:"status"`
		Models   []string `json:"models"`
	}
	byName := map[string]providerJSON{}
	for _, provider := range providers.Providers {
		byName[provider.Name] = provider
	}
	p := byName["nvidia"]
	if p.Name != "nvidia" || p.Endpoint == nil || *p.Endpoint != "https://x" || p.KeyLabel != "MISSING_API_KEY" || p.Status != "missing" || p.Models == nil {
		t.Fatalf("provider entry = %#v", p)
	}
	missingEndpoint := byName["nvidia-empty"]
	if missingEndpoint.Name != "nvidia-empty" || missingEndpoint.Endpoint != nil {
		t.Fatalf("empty endpoint provider = %#v, want endpoint omitted", missingEndpoint)
	}
}

// ─── helpers ────────────────────────────────────────────────────────────────

func encode(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := writeJSON(&buf, v); err != nil {
		t.Fatalf("writeJSON: %v", err)
	}
	return buf.Bytes()
}

func mustDecode(t *testing.T, data []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("decode: %v; payload=%s", err, string(data))
	}
}

func decodeVMTest(t *testing.T, payload vmTestJSON) vmTestJSON {
	t.Helper()
	var decoded vmTestJSON
	mustDecode(t, encode(t, payload), &decoded)
	return decoded
}
