// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/internal/config"
	"ansy/oca/internal/managedgateway"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/router"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/sandboxcfg"
)

// seedRouterConfig points the config dir at a temp HOME and writes a router
// config containing the given routes plus a single "openai" provider.
func seedRouterConfig(t *testing.T, routes map[string]router.Route) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfgPath := filepath.Join(home, ".noca", "router.yaml")
	cfg := router.Config{
		Listen: "127.0.0.1:8090",
		Providers: map[string]router.Provider{
			"openai": {Type: "openai", APIKeyEnv: "OPENAI_API_KEY"},
		},
		Routes: routes,
	}
	if err := router.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	return cfgPath
}

// runRouteUpdate sets every flag on the package-global update command (so no
// stale value leaks between tests) and invokes it for oldAlias. Empty strings
// (and "0" for timeout) mean "leave unchanged".
func runRouteUpdate(t *testing.T, oldAlias, alias, provider, model, capability, timeout string) error {
	t.Helper()
	cmd := routerRouteUpdateCmd
	for name, value := range map[string]string{
		"alias":      alias,
		"provider":   provider,
		"model":      model,
		"capability": capability,
		"timeout":    timeout,
	} {
		if err := cmd.Flags().Set(name, value); err != nil {
			t.Fatalf("set --%s=%q: %v", name, value, err)
		}
	}
	return cmd.RunE(cmd, []string{oldAlias})
}

func TestRouterRouteUpdateAppliesCapability(t *testing.T) {
	cfgPath := seedRouterConfig(t, map[string]router.Route{
		"noca/planning": {Provider: "openai", Model: "cua-vl-72b", Capability: router.CapabilityChat, Timeout: 60},
	})

	if err := runRouteUpdate(t, "noca/planning", "noca/planning", "openai", "cua-vl-72b", router.CapabilityParser, "90"); err != nil {
		t.Fatalf("route update RunE error = %v", err)
	}

	updated, err := router.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	route, ok := updated.Routes["noca/planning"]
	if !ok {
		t.Fatal("route noca/planning missing after update")
	}
	if route.Capability != router.CapabilityParser {
		t.Fatalf("route capability = %q, want %q", route.Capability, router.CapabilityParser)
	}
	if route.Timeout != 90 {
		t.Fatalf("route timeout = %d, want 90", route.Timeout)
	}
}

func TestRouterRouteUpdatePreservesUnspecifiedFields(t *testing.T) {
	cfgPath := seedRouterConfig(t, map[string]router.Route{
		"noca/planning": {Provider: "openai", Model: "cua-vl-72b", Capability: router.CapabilityParser, Timeout: 60},
	})

	// Change only --timeout; everything else should be preserved.
	if err := runRouteUpdate(t, "noca/planning", "", "", "", "", "120"); err != nil {
		t.Fatalf("route update RunE error = %v", err)
	}

	updated, err := router.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	route, ok := updated.Routes["noca/planning"]
	if !ok {
		t.Fatal("route noca/planning missing after update")
	}
	if route.Provider != "openai" || route.Model != "cua-vl-72b" || route.Capability != router.CapabilityParser {
		t.Fatalf("unspecified fields changed: %+v", route)
	}
	if route.Timeout != 120 {
		t.Fatalf("route timeout = %d, want 120", route.Timeout)
	}
}

func TestRouterRouteUpdateInvalidProviderLeavesRouteIntact(t *testing.T) {
	original := router.Route{Provider: "openai", Model: "cua-vl-72b", Capability: router.CapabilityChat, Timeout: 60}
	cfgPath := seedRouterConfig(t, map[string]router.Route{
		"noca/planning": original,
	})

	err := runRouteUpdate(t, "noca/planning", "noca/planning", "does-not-exist", "cua-vl-72b", router.CapabilityChat, "60")
	if err == nil {
		t.Fatal("expected error updating route with non-existent provider, got nil")
	}

	reloaded, loadErr := router.LoadConfig(cfgPath)
	if loadErr != nil {
		t.Fatalf("LoadConfig() error = %v", loadErr)
	}
	route, ok := reloaded.Routes["noca/planning"]
	if !ok {
		t.Fatal("route noca/planning was removed after a failed update")
	}
	if route != original {
		t.Fatalf("route mutated after failed update: got %+v, want %+v", route, original)
	}
}

func TestRouterRouteUpdateAliasCollisionIsRejected(t *testing.T) {
	routeA := router.Route{Provider: "openai", Model: "model-a", Capability: router.CapabilityChat, Timeout: 60}
	routeB := router.Route{Provider: "openai", Model: "model-b", Capability: router.CapabilityParser, Timeout: 90}
	cfgPath := seedRouterConfig(t, map[string]router.Route{
		"noca/a": routeA,
		"noca/b": routeB,
	})

	err := runRouteUpdate(t, "noca/a", "noca/b", "openai", "model-a", router.CapabilityChat, "60")
	if err == nil {
		t.Fatal("expected error renaming route onto an existing alias, got nil")
	}

	reloaded, loadErr := router.LoadConfig(cfgPath)
	if loadErr != nil {
		t.Fatalf("LoadConfig() error = %v", loadErr)
	}
	gotA, okA := reloaded.Routes["noca/a"]
	if !okA || gotA != routeA {
		t.Fatalf("route noca/a changed or removed after rejected rename: got %+v (present=%v), want %+v", gotA, okA, routeA)
	}
	gotB, okB := reloaded.Routes["noca/b"]
	if !okB || gotB != routeB {
		t.Fatalf("route noca/b clobbered after rejected rename: got %+v (present=%v), want %+v", gotB, okB, routeB)
	}
}

func TestRouterProbeUsesManagedSandboxScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubManagedGatewayManifest(t)
	if err := sandbox.NewStore(config.SandboxesPath()).UpsertSandbox(sandbox.Record{ID: "probe", Mode: "managed", Workspace: "other"}); err != nil {
		t.Fatal(err)
	}
	originalResolve, originalEnsure := resolveGatewayRuntime, ensureRouterRunningForProbe
	t.Cleanup(func() { resolveGatewayRuntime, ensureRouterRunningForProbe = originalResolve, originalEnsure })
	fake := &fakeGatewayRuntime{result: openshell.Result{Stdout: `{"pong":true}`}}
	resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) { return fake, nil }
	ensured := false
	originalReconcile := reconcileRouterPolicyForProbe
	t.Cleanup(func() { reconcileRouterPolicyForProbe = originalReconcile })
	originalURLs := reconcileRouterURLsForProbe
	t.Cleanup(func() { reconcileRouterURLsForProbe = originalURLs })
	urlsRepaired := false
	reconcileRouterURLsForProbe = func(_ context.Context, _ sandboxcfg.CommandRunner, target string, codex bool) error {
		if target != "probe" || codex {
			t.Fatalf("URL repair target = %q, codex = %t", target, codex)
		}
		urlsRepaired = true
		return nil
	}
	repaired := false
	reconcileRouterPolicyForProbe = func(_ context.Context, _ sandbox.ConfigRuntime, target string) error {
		if target != "probe" {
			t.Fatalf("repair target = %q", target)
		}
		repaired = true
		return nil
	}
	ensureRouterRunningForProbe = func(string) error { ensured = true; return nil }
	if err := routerProbeCmd.RunE(routerProbeCmd, []string{"probe"}); err != nil {
		t.Fatal(err)
	}
	if !ensured || !repaired || !urlsRepaired {
		t.Fatal("router startup, sandbox policy repair, or client URL repair was skipped")
	}
	wantPrefix := []string{"--gateway", "noca-test", "--gateway-endpoint", "https://127.0.0.1:8080", "--workspace", "other", "sandbox", "exec"}
	if len(fake.args) < len(wantPrefix) || strings.Join(fake.args[:len(wantPrefix)], "\x00") != strings.Join(wantPrefix, "\x00") {
		t.Fatalf("probe args = %#v, want prefix %#v", fake.args, wantPrefix)
	}
}

func TestRouterProbeRejectsBindingDriftBeforeStartingRouter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubManagedGatewayManifest(t)
	if err := sandbox.NewStore(config.SandboxesPath()).UpsertSandbox(sandbox.Record{ID: "probe", Mode: "managed", GatewayName: "external", GatewayEndpoint: "https://external"}); err != nil {
		t.Fatal(err)
	}
	originalResolve, originalEnsure := resolveGatewayRuntime, ensureRouterRunningForProbe
	t.Cleanup(func() { resolveGatewayRuntime, ensureRouterRunningForProbe = originalResolve, originalEnsure })
	resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) {
		t.Fatal("binding drift must fail before runtime resolution")
		return nil, nil
	}
	ensured := false
	ensureRouterRunningForProbe = func(string) error { ensured = true; return nil }
	err := routerProbeCmd.RunE(routerProbeCmd, []string{"probe"})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("error = %v", err)
	}
	if ensured {
		t.Fatal("router was started before scope validation")
	}
}

func TestNewSupervisorKeepsRouterAvailableWhenManagedGatewayIsMissing(t *testing.T) {
	cfgPath := seedRouterConfig(t, map[string]router.Route{
		"noca/planning": {Provider: "openai", Model: "model", Capability: router.CapabilityChat, Timeout: 60},
	})
	cfg, err := router.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PublicURL = "http://host.openshell.internal:8090/v1"
	if err := router.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	originalResolve, originalLoad := resolveGatewayRuntime, loadGatewayManifest
	t.Cleanup(func() { resolveGatewayRuntime, loadGatewayManifest = originalResolve, originalLoad })
	loadGatewayManifest = func() (managedgateway.Manifest, error) {
		t.Fatal("router startup must not load a gateway manifest")
		return managedgateway.Manifest{}, nil
	}
	resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) {
		t.Fatal("invalid manifest must fail before OpenShell resolution")
		return nil, nil
	}
	sup, err := newSupervisor(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if sup.ListenAddr != "127.0.0.1:8090" || sup.ConfigPath != cfgPath {
		t.Fatalf("unexpected supervisor: %+v", sup)
	}
}
