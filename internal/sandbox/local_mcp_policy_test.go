// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"ansy/oca/internal/localmcp"
	"go.yaml.in/yaml/v3"
)

func TestPatchLocalMCPPolicyAddsExactBlockWhenAbsent(t *testing.T) {
	input := []byte(`version: 1
filesystem_policy:
  include_workdir: true
landlock:
  compatibility: best_effort
process:
  run_as_user: sandbox
`)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	policy := decodeSandboxPolicy(t, output)
	want := desiredLocalMCPPolicy(endpoints, "192.168.7.9")
	if got := policy.NetworkPolicies["allow_local_mcp"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("allow_local_mcp = %#v, want %#v", got, want)
	}
	if !reflect.DeepEqual(policy.FilesystemPolicy, map[string]any{"include_workdir": true}) {
		t.Fatalf("filesystem_policy = %#v", policy.FilesystemPolicy)
	}
	if !reflect.DeepEqual(policy.Landlock, map[string]any{"compatibility": "best_effort"}) {
		t.Fatalf("landlock = %#v", policy.Landlock)
	}
	if !reflect.DeepEqual(policy.Process, map[string]any{"run_as_user": "sandbox"}) {
		t.Fatalf("process = %#v", policy.Process)
	}
}

func TestPatchLocalMCPPolicyExactlyReplacesStaleBlock(t *testing.T) {
	input := []byte(`version: 1
network_policies:
  allow_local_mcp:
    name: stale-local-mcp
    endpoints:
      - host: stale.example.com
        allowed_ips:
          - 10.0.0.1
        port: 9000
        protocol: http
        rules:
          - path: /**
    binaries:
      - path: /usr/bin/stale-client
`)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	policy := decodeSandboxPolicy(t, output)
	want := desiredLocalMCPPolicy(endpoints, "192.168.7.9")
	if got := policy.NetworkPolicies["allow_local_mcp"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("allow_local_mcp = %#v, want exact replacement %#v", got, want)
	}
}

func TestPatchLocalMCPPolicyRemovesBlockForEmptyEndpoints(t *testing.T) {
	input := []byte(`version: 1
network_policies:
  allow_other:
    name: other
    endpoints:
      - host: example.com
        port: 443
    binaries:
      - path: /usr/bin/curl
  allow_local_mcp:
    name: local-mcp
    endpoints:
      - host: host.openshell.internal
        port: 8091
    binaries:
      - path: /usr/local/bin/python3
`)
	before := decodeSandboxPolicy(t, input)

	output, changed, err := patchLocalMCPPolicy(input, nil, "not-an-ip")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	after := decodeSandboxPolicy(t, output)
	if _, ok := after.NetworkPolicies["allow_local_mcp"]; ok {
		t.Fatalf("allow_local_mcp still present: %#v", after.NetworkPolicies["allow_local_mcp"])
	}
	if !reflect.DeepEqual(after.NetworkPolicies["allow_other"], before.NetworkPolicies["allow_other"]) {
		t.Fatalf("allow_other = %#v, want %#v", after.NetworkPolicies["allow_other"], before.NetworkPolicies["allow_other"])
	}
}

func TestPatchLocalMCPPolicyEmptyEndpointsWithoutBlockIsByteIdentical(t *testing.T) {
	input := []byte("# keep this formatting\nversion: 1\nnetwork_policies:\n  allow_other: {name: other, endpoints: [], binaries: []}\n")

	output, changed, err := patchLocalMCPPolicy(input, nil, "not-an-ip")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if changed {
		t.Fatal("patchLocalMCPPolicy() changed = true, want false")
	}
	if !bytes.Equal(output, input) {
		t.Fatalf("patchLocalMCPPolicy() output = %q, want byte-identical %q", output, input)
	}
}

func TestPatchLocalMCPPolicyExactBlockIsByteIdentical(t *testing.T) {
	input := []byte(`# exact policy formatting must survive
version: 1
network_policies:
  allow_local_mcp:
    name: local-mcp
    endpoints:
      - host: host.openshell.internal
        port: 8091
    binaries:
      - path: /usr/local/bin/codex*
      - path: /usr/local/lib/node_modules/@openai/codex/bin/codex.js
      - path: /usr/local/bin/python3
      - path: /usr/local/bin/python3.12
`)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if changed {
		t.Fatal("patchLocalMCPPolicy() changed = true, want false")
	}
	if !bytes.Equal(output, input) {
		t.Fatalf("patchLocalMCPPolicy() output = %q, want byte-identical %q", output, input)
	}
}

func TestPatchLocalMCPPolicyPreservesTopLevelSectionsAndUnrelatedNetworkPolicy(t *testing.T) {
	input := []byte(`version: 1
network_policies:
  allow_other:
    name: other
    endpoints:
      - host: example.com
        allowed_ips:
          - 203.0.113.10
        port: 443
        protocol: https
        rules:
          - path: /api/**
    binaries:
      - path: /usr/bin/curl
filesystem_policy:
  include_workdir: true
  read_only:
    - /
landlock:
  compatibility: best_effort
process:
  run_as_user: sandbox
  run_as_group: sandbox
`)
	before := decodeSandboxPolicy(t, input)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	after := decodeSandboxPolicy(t, output)
	if !reflect.DeepEqual(after.FilesystemPolicy, before.FilesystemPolicy) {
		t.Fatalf("filesystem_policy = %#v, want %#v", after.FilesystemPolicy, before.FilesystemPolicy)
	}
	if !reflect.DeepEqual(after.Landlock, before.Landlock) {
		t.Fatalf("landlock = %#v, want %#v", after.Landlock, before.Landlock)
	}
	if !reflect.DeepEqual(after.Process, before.Process) {
		t.Fatalf("process = %#v, want %#v", after.Process, before.Process)
	}
	if !reflect.DeepEqual(after.NetworkPolicies["allow_other"], before.NetworkPolicies["allow_other"]) {
		t.Fatalf("allow_other = %#v, want %#v", after.NetworkPolicies["allow_other"], before.NetworkPolicies["allow_other"])
	}
}

func TestPatchLocalMCPPolicyPreservesUnknownTopLevelFields(t *testing.T) {
	input := []byte(`version: 1
network_policies: {}
unmanaged_mapping:
  nested: true
unmanaged_sequence:
  - alpha
  - beta
unmanaged_scalar: keep-me
`)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}
	before := decodeYAMLDocument(t, input)

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	after := decodeYAMLDocument(t, output)
	for _, key := range []string{"unmanaged_mapping", "unmanaged_sequence", "unmanaged_scalar"} {
		assertMappingValueSemanticallyEqual(t, before.Content[0], after.Content[0], key)
	}
}

func TestPatchLocalMCPPolicyPreservesUnknownFieldsInUnrelatedNetworkPolicy(t *testing.T) {
	input := []byte(`version: 1
network_policies:
  allow_other:
    name: other
    endpoints: []
    binaries: []
    unmanaged_scalar: keep-me
    unmanaged_mapping:
      nested: true
`)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}
	before := decodeYAMLDocument(t, input)
	beforeNetworkPolicies := requireMappingValue(t, before.Content[0], "network_policies")

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	after := decodeYAMLDocument(t, output)
	afterNetworkPolicies := requireMappingValue(t, after.Content[0], "network_policies")
	assertMappingValueSemanticallyEqual(t, beforeNetworkPolicies, afterNetworkPolicies, "allow_other")
}

func TestPatchLocalMCPPolicyPreservesExplicitNullSequenceAndMapping(t *testing.T) {
	input := []byte(`version: 1
network_policies: {}
filesystem_policy: null
landlock: []
process: {}
`)
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	after := decodeYAMLDocument(t, output)
	tests := []struct {
		key  string
		kind yaml.Kind
		tag  string
	}{
		{key: "filesystem_policy", kind: yaml.ScalarNode, tag: "!!null"},
		{key: "landlock", kind: yaml.SequenceNode, tag: "!!seq"},
		{key: "process", kind: yaml.MappingNode, tag: "!!map"},
	}
	for _, test := range tests {
		t.Run(test.key, func(t *testing.T) {
			node := requireMappingValue(t, after.Content[0], test.key)
			if node.Kind != test.kind || node.Tag != test.tag || len(node.Content) != 0 {
				t.Fatalf("%s = {kind: %v, tag: %q, content: %d}, want {kind: %v, tag: %q, content: 0}", test.key, node.Kind, node.Tag, len(node.Content), test.kind, test.tag)
			}
		})
	}
}

func TestPatchLocalMCPPolicyReplacesExactBlockWithUnknownField(t *testing.T) {
	input := exactLocalMCPPolicyWithUnknownField()
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	document := decodeYAMLDocument(t, output)
	networkPolicies := requireMappingValue(t, document.Content[0], "network_policies")
	localPolicy := requireMappingValue(t, networkPolicies, "allow_local_mcp")
	if _, ok := mappingValue(localPolicy, "unmanaged_extra"); ok {
		t.Fatalf("allow_local_mcp retained unmanaged_extra:\n%s", output)
	}
}

func TestPatchLocalMCPPolicyGeneratedOutputIsByteIdenticalOnSecondApply(t *testing.T) {
	input := exactLocalMCPPolicyWithUnknownField()
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}

	first, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("first patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("first patchLocalMCPPolicy() changed = false, want true")
	}

	second, changed, err := patchLocalMCPPolicy(first, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("second patchLocalMCPPolicy() error = %v", err)
	}
	if changed {
		t.Fatal("second patchLocalMCPPolicy() changed = true, want false")
	}
	if !bytes.Equal(second, first) {
		t.Fatalf("second patchLocalMCPPolicy() output = %q, want byte-identical %q", second, first)
	}
}

func TestPatchLocalMCPPolicyRejectsDuplicateTargetKeys(t *testing.T) {
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{
			name: "network policies",
			input: `version: 1
network_policies: {}
network_policies: {}
`,
			wantErr: `active sandbox policy root: duplicate key "network_policies"`,
		},
		{
			name: "local MCP policy",
			input: `version: 1
network_policies:
  allow_local_mcp: {}
  allow_local_mcp: {}
`,
			wantErr: `active sandbox policy network_policies: duplicate key "allow_local_mcp"`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output, changed, err := patchLocalMCPPolicy([]byte(test.input), endpoints, "192.168.7.9")
			if err == nil {
				t.Fatalf("patchLocalMCPPolicy() error = nil, want %q", test.wantErr)
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("patchLocalMCPPolicy() error = %q, want substring %q", err, test.wantErr)
			}
			if changed {
				t.Fatal("patchLocalMCPPolicy() changed = true, want false")
			}
			if output != nil {
				t.Fatalf("patchLocalMCPPolicy() output = %q, want nil", output)
			}
		})
	}
}

func TestPatchLocalMCPPolicyRejectsMalformedMappingKinds(t *testing.T) {
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "host.openshell.internal",
		Port: 8091,
	}}
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{
			name:    "root",
			input:   "- version: 1\n",
			wantErr: "active sandbox policy root must be a mapping",
		},
		{
			name:    "network policies",
			input:   "version: 1\nnetwork_policies: []\n",
			wantErr: "active sandbox policy network_policies must be a mapping",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output, changed, err := patchLocalMCPPolicy([]byte(test.input), endpoints, "192.168.7.9")
			if err == nil {
				t.Fatalf("patchLocalMCPPolicy() error = nil, want %q", test.wantErr)
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("patchLocalMCPPolicy() error = %q, want substring %q", err, test.wantErr)
			}
			if changed {
				t.Fatal("patchLocalMCPPolicy() changed = true, want false")
			}
			if output != nil {
				t.Fatalf("patchLocalMCPPolicy() output = %q, want nil", output)
			}
		})
	}
}

func TestPatchLocalMCPPolicyRejectsInvalidIPOnlyForNonemptyEndpoints(t *testing.T) {
	input := []byte("version: 1\n")
	endpoints := []localmcp.NetworkEndpoint{{
		Name: "documents",
		Host: "remote.example",
		Port: 8091,
	}}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "not-an-ip")
	if err == nil {
		t.Fatal("patchLocalMCPPolicy() error = nil, want invalid IP error")
	}
	if !strings.Contains(err.Error(), `local MCP resolved address "not-an-ip" is not an IP`) {
		t.Fatalf("patchLocalMCPPolicy() error = %q", err)
	}
	if changed {
		t.Fatal("patchLocalMCPPolicy() changed = true, want false")
	}
	if output != nil {
		t.Fatalf("patchLocalMCPPolicy() output = %q, want nil", output)
	}
}

func TestPatchLocalMCPPolicyPreservesEndpointInputOrder(t *testing.T) {
	input := []byte("version: 1\nnetwork_policies: {}\n")
	endpoints := []localmcp.NetworkEndpoint{
		{Name: "second", Host: "host.openshell.internal", Port: 8092},
		{Name: "first", Host: "host.openshell.internal", Port: 8091},
	}

	output, changed, err := patchLocalMCPPolicy(input, endpoints, "192.168.7.9")
	if err != nil {
		t.Fatalf("patchLocalMCPPolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("patchLocalMCPPolicy() changed = false, want true")
	}

	policy := decodeSandboxPolicy(t, output)
	want := desiredLocalMCPPolicy(endpoints, "192.168.7.9")
	if got := policy.NetworkPolicies["allow_local_mcp"].Endpoints; !reflect.DeepEqual(got, want.Endpoints) {
		t.Fatalf("allow_local_mcp endpoints = %#v, want input order %#v", got, want.Endpoints)
	}
}

func decodeSandboxPolicy(t *testing.T, input []byte) sandboxPolicyFile {
	t.Helper()

	var policy sandboxPolicyFile
	if err := yaml.Unmarshal(input, &policy); err != nil {
		t.Fatalf("decode sandbox policy: %v", err)
	}
	return policy
}

func desiredLocalMCPPolicy(endpoints []localmcp.NetworkEndpoint, allowedIP string) networkPolicy {
	wantEndpoints := make([]networkEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		wantEndpoints = append(wantEndpoints, networkEndpoint{
			Host:       endpoint.Host,
			AllowedIPs: nil,
			Port:       endpoint.Port,
		})
	}
	return networkPolicy{
		Name:      "local-mcp",
		Endpoints: wantEndpoints,
		Binaries: []networkBinary{
			{Path: "/usr/local/bin/codex*"},
			{Path: "/usr/local/lib/node_modules/@openai/codex/bin/codex.js"},
			{Path: "/usr/local/bin/python3"},
			{Path: "/usr/local/bin/python3.12"},
		},
	}
}

func exactLocalMCPPolicyWithUnknownField() []byte {
	return []byte(`version: 1
network_policies:
  allow_local_mcp:
    name: local-mcp
    endpoints:
      - host: host.openshell.internal
        allowed_ips:
          - 192.168.7.9
        port: 8091
    binaries:
      - path: /usr/local/bin/codex*
      - path: /usr/local/lib/node_modules/@openai/codex/bin/codex.js
      - path: /usr/local/bin/python3
      - path: /usr/local/bin/python3.12
    unmanaged_extra: remove-me
`)
}

func decodeYAMLDocument(t *testing.T, input []byte) *yaml.Node {
	t.Helper()

	var document yaml.Node
	if err := yaml.Unmarshal(input, &document); err != nil {
		t.Fatalf("decode YAML document: %v", err)
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
		t.Fatalf("YAML document = {kind: %v, content: %d}, want one document root", document.Kind, len(document.Content))
	}
	return &document
}

func assertMappingValueSemanticallyEqual(t *testing.T, before, after *yaml.Node, key string) {
	t.Helper()

	beforeValue := requireMappingValue(t, before, key)
	afterValue := requireMappingValue(t, after, key)
	var beforeDecoded, afterDecoded any
	if err := beforeValue.Decode(&beforeDecoded); err != nil {
		t.Fatalf("decode before %q: %v", key, err)
	}
	if err := afterValue.Decode(&afterDecoded); err != nil {
		t.Fatalf("decode after %q: %v", key, err)
	}
	if !reflect.DeepEqual(afterDecoded, beforeDecoded) {
		t.Fatalf("%s = %#v, want preserved %#v", key, afterDecoded, beforeDecoded)
	}
}

func requireMappingValue(t *testing.T, mapping *yaml.Node, key string) *yaml.Node {
	t.Helper()

	value, ok := mappingValue(mapping, key)
	if !ok {
		t.Fatalf("mapping missing %q", key)
	}
	return value
}

func mappingValue(mapping *yaml.Node, key string) (*yaml.Node, bool) {
	if mapping.Kind != yaml.MappingNode {
		return nil, false
	}
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1], true
		}
	}
	return nil, false
}
