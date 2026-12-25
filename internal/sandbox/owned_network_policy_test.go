// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
	"go.yaml.in/yaml/v3"
)

type policyMemoryRuntime struct {
	policy   string
	sets     int
	failNext bool
}

func (r *policyMemoryRuntime) CurrentCompatibility() openshell.Compatibility {
	return openshell.Compatibility{}
}

func (r *policyMemoryRuntime) EnsureBinary(context.Context) (string, error) {
	return "openshell", nil
}

func (r *policyMemoryRuntime) Run(_ context.Context, args ...string) (openshell.Result, error) {
	if len(args) >= 2 && args[0] == "policy" && args[1] == "get" {
		return openshell.Result{Stdout: r.policy}, nil
	}
	if len(args) == 6 && args[0] == "policy" && args[1] == "set" && args[2] == "--policy" && args[4] == "--wait" {
		data, err := os.ReadFile(args[3])
		if err != nil {
			return openshell.Result{}, err
		}
		r.policy = string(data)
		r.sets++
		if r.failNext {
			r.failNext = false
			return openshell.Result{}, errors.New("candidate activation failed")
		}
		return openshell.Result{}, nil
	}
	return openshell.Result{}, errors.New("unexpected command: " + strings.Join(args, " "))
}

func policyFixture(t *testing.T) string {
	t.Helper()
	files, err := sandboxpkg.EmbeddedFiles(sandboxpkg.PackageConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return files["policy.yaml"]
}

func TestOwnedPolicyCompositionRelinkAndUnlink(t *testing.T) {
	r := &policyMemoryRuntime{policy: policyFixture(t)}
	if err := updateVMPolicy(t.Context(), r, "sandbox", "10.0.0.1", true); err != nil {
		t.Fatal(err)
	}
	if err := updateVMPolicy(t.Context(), r, "sandbox", "10.0.0.2", true); err != nil {
		t.Fatal(err)
	}
	var policy sandboxPolicyFile
	if err := yaml.Unmarshal([]byte(r.policy), &policy); err != nil {
		t.Fatal(err)
	}
	vm := policy.NetworkPolicies["noca_vm_services"]
	if len(vm.Endpoints) != 3 {
		t.Fatalf("VM endpoints: %+v", vm.Endpoints)
	}
	for _, endpoint := range vm.Endpoints {
		if endpoint.Host != "10.0.0.2" || endpoint.TLS != "skip" || endpoint.Protocol != "" || len(endpoint.Rules) != 0 {
			t.Fatalf("invalid VM endpoint: %+v", endpoint)
		}
	}
	for _, binary := range vm.Binaries {
		if binary.Path == "*" {
			t.Fatal("VM allows every binary")
		}
	}
	if len(policy.NetworkPolicies["noca_router"].Endpoints) != 1 {
		t.Fatal("VM update removed router")
	}
	if err := updateVMPolicy(t.Context(), r, "sandbox", "10.0.0.2", false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.policy, "noca_vm_services") {
		t.Fatal("unlink retained VM access")
	}
	if !strings.Contains(r.policy, "noca_router") {
		t.Fatal("unlink removed router access")
	}
}

func TestRouterPolicyRepairPreservesVMAndMCPAndIsIdempotent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r := &policyMemoryRuntime{policy: `version: 1
filesystem_policy: {read_only: [/usr]}
network_policies:
  noca_router:
    endpoints: [{host: old-host, port: 1234}]
  noca_vm_services:
    endpoints: [{host: 10.0.0.2, port: 8000, tls: skip}]
  noca_local_mcp:
    endpoints: [{host: host.openshell.internal, port: 19000}]
`}
	if err := ReconcileRouterPolicy(t.Context(), r, "sandbox"); err != nil {
		t.Fatal(err)
	}
	var policy map[string]any
	if err := yaml.Unmarshal([]byte(r.policy), &policy); err != nil {
		t.Fatal(err)
	}
	network := policy["network_policies"].(map[string]any)
	for _, key := range []string{"noca_vm_services", "noca_local_mcp"} {
		if network[key] == nil {
			t.Fatalf("lost %s", key)
		}
	}
	if policy["filesystem_policy"] == nil || strings.Contains(r.policy, "old-host") || !strings.Contains(r.policy, "port: 8090") {
		t.Fatal("repair did not preserve expected policy")
	}
	before := r.policy
	if err := ReconcileRouterPolicy(t.Context(), r, "sandbox"); err != nil {
		t.Fatal(err)
	}
	if r.sets != 1 || r.policy != before {
		t.Fatal("unchanged router block caused another mutation")
	}
}

func TestPolicyActivationFailureRestoresPreviousPolicy(t *testing.T) {
	r := &policyMemoryRuntime{policy: policyFixture(t), failNext: true}
	before := r.policy
	err := updateVMPolicy(t.Context(), r, "sandbox", "10.0.0.1", true)
	if err == nil || !strings.Contains(err.Error(), "activation failed") {
		t.Fatalf("update error = %v", err)
	}
	if r.sets != 2 || r.policy != before {
		t.Fatal("previous complete policy was not restored")
	}
}

func TestOwnedPolicyRejectsDuplicateKeys(t *testing.T) {
	input := []byte("version: 1\nnetwork_policies:\n  noca_router: {}\n  noca_router: {}\n")
	if _, _, err := patchOwnedNetworkPolicy(input, "noca_router", nil); err == nil {
		t.Fatal("duplicate owned key accepted")
	}
}

func TestMCPActivationFailureRestoresRouterAndVMPolicy(t *testing.T) {
	r := &policyMemoryRuntime{policy: policyFixture(t)}
	if err := updateVMPolicy(t.Context(), r, "sandbox", "10.0.0.1", true); err != nil {
		t.Fatal(err)
	}
	before := r.policy
	r.failNext = true
	m := &Manager{Runtime: r}
	err := m.reconcileLocalMCPPolicy(t.Context(), "sandbox", []localmcp.NetworkEndpoint{{Host: localMCPHost, Port: 19000}})
	if err == nil || !strings.Contains(err.Error(), "activation failed") {
		t.Fatalf("update error = %v", err)
	}
	if r.sets != 3 || r.policy != before {
		t.Fatal("MCP failure did not restore complete router and VM policy")
	}
}
