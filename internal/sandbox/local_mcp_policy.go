// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"sort"
	"strings"
	"time"

	"ansy/oca/internal/localmcp"
	"go.yaml.in/yaml/v3"
)

const localMCPHost = "host.openshell.internal"

var localMCPClientBinaries = []string{
	"/usr/local/bin/codex*",
	"/usr/local/lib/node_modules/@openai/codex/bin/codex.js",
	"/usr/local/bin/python3",
	"/usr/local/bin/python3.12",
}

type sandboxPolicyFile struct {
	Version          int                      `yaml:"version"`
	FilesystemPolicy any                      `yaml:"filesystem_policy,omitempty"`
	Landlock         any                      `yaml:"landlock,omitempty"`
	Process          any                      `yaml:"process,omitempty"`
	NetworkPolicies  map[string]networkPolicy `yaml:"network_policies"`
}

type networkPolicy struct {
	Name      string            `yaml:"name"`
	Endpoints []networkEndpoint `yaml:"endpoints"`
	Binaries  []networkBinary   `yaml:"binaries"`
}

type networkEndpoint struct {
	Host       string   `yaml:"host"`
	AllowedIPs []string `yaml:"allowed_ips,omitempty"`
	Port       int      `yaml:"port"`
	Protocol   string   `yaml:"protocol,omitempty"`
	TLS        string   `yaml:"tls,omitempty"`
	Rules      []any    `yaml:"rules,omitempty"`
}

type networkBinary struct {
	Path string `yaml:"path"`
}

func (m *Manager) reconcileLocalMCPPolicy(ctx context.Context, sandboxID string, endpoints []localmcp.NetworkEndpoint) error {
	if m == nil || m.Runtime == nil {
		return fmt.Errorf("read local MCP policy: sandbox runtime is required")
	}
	result, err := m.Runtime.Run(ctx, "policy", "get", sandboxID, "--base")
	if err != nil {
		return fmt.Errorf("read local MCP policy: %w", err)
	}
	policyYAML := extractPolicyYAML(result.Stdout)
	if strings.TrimSpace(policyYAML) == "" {
		return fmt.Errorf("read local MCP policy: empty policy output")
	}

	endpoints, err = m.resolveLocalMCPEndpoints(ctx, sandboxID, endpoints)
	if err != nil {
		return err
	}

	patched, changed, err := patchLocalMCPPolicy([]byte(policyYAML), endpoints, "")
	if err != nil {
		return fmt.Errorf("reconcile local MCP policy: %w", err)
	}
	if !changed {
		return nil
	}
	if err := applyOwnedNetworkPolicy(ctx, m.Runtime, sandboxID, []byte(policyYAML), patched); err != nil {
		return fmt.Errorf("apply local MCP policy: %w", err)
	}
	return nil
}

func (m *Manager) resolveLocalMCPEndpoints(ctx context.Context, sandboxID string, endpoints []localmcp.NetworkEndpoint) ([]localmcp.NetworkEndpoint, error) {
	endpoints = append([]localmcp.NetworkEndpoint(nil), endpoints...)
	resolved := map[string][]string{}
	for i, endpoint := range endpoints {
		if endpoint.Host == localMCPHost {
			endpoints[i].AllowedIPs = nil
			continue
		}
		ip, ok := resolved[endpoint.Host]
		if !ok {
			var err error
			ip, err = m.resolveMCPHostIPs(ctx, sandboxID, endpoint)
			if err != nil {
				return nil, err
			}
			resolved[endpoint.Host] = ip
		}
		endpoints[i].AllowedIPs = ip
	}
	return endpoints, nil
}

func (m *Manager) resolveMCPHostIPs(ctx context.Context, sandboxID string, endpoint localmcp.NetworkEndpoint) ([]string, error) {
	// Ordinary DNS runs on the CLI host; workload DNS uses synthetic addresses.
	if endpoint.Host == localMCPHost {
		return nil, nil
	}
	if address, err := netip.ParseAddr(endpoint.Host); err == nil {
		return []string{address.String()}, nil
	}
	lookup := m.LookupMCPHost
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addresses, err := lookup(ctx, endpoint.Host)
	if err != nil {
		return nil, fmt.Errorf("resolve MCP host %q from CLI host: %w", endpoint.Host, err)
	}
	var resolved []string
	for _, address := range addresses {
		if address.IsValid() {
			resolved = append(resolved, address.String())
		}
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("resolve MCP host %q from CLI host: no IP addresses", endpoint.Host)
	}
	return canonicalMCPIPs(resolved), nil
}

func canonicalMCPIPs(addresses []string) []string {
	unique := map[string]bool{}
	for _, address := range addresses {
		unique[address] = true
	}
	result := make([]string, 0, len(unique))
	for address := range unique {
		result = append(result, address)
	}
	sort.Strings(result)
	return result
}

func extractPolicyYAML(output string) string {
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	return output
}

func patchLocalMCPPolicy(input []byte, endpoints []localmcp.NetworkEndpoint, allowedIP string) ([]byte, bool, error) {
	if err := validateLocalMCPAllowedIP(endpoints, allowedIP); err != nil {
		return nil, false, err
	}
	policy, err := decodeLocalMCPPolicy(input)
	if err != nil {
		return nil, false, err
	}
	changed, err := policy.apply(endpoints, allowedIP)
	if err != nil || !changed {
		return unchangedLocalMCPPolicyResult(input, changed, err)
	}
	output, err := yaml.Marshal(policy.document)
	if err != nil {
		return nil, false, fmt.Errorf("encode active sandbox policy: %w", err)
	}
	return output, true, nil
}

type localMCPPolicyDocument struct {
	document        *yaml.Node
	root            *yaml.Node
	networkPolicies *yaml.Node
	localMCPIndex   int
}

func validateLocalMCPAllowedIP(endpoints []localmcp.NetworkEndpoint, allowedIP string) error {
	if len(endpoints) == 0 {
		return nil
	}
	for _, endpoint := range endpoints {
		if endpoint.Host == localMCPHost && len(endpoint.AllowedIPs) == 0 {
			continue
		}
		ips := endpoint.AllowedIPs
		if endpoint.Host == localMCPHost {
			ips = nil
		} else if len(ips) == 0 {
			ips = []string{allowedIP}
		}
		for _, ip := range ips {
			if _, err := netip.ParseAddr(ip); err != nil {
				return fmt.Errorf("local MCP resolved address %q is not an IP: %w", ip, err)
			}
		}
	}
	return nil
}

func decodeLocalMCPPolicy(input []byte) (localMCPPolicyDocument, error) {
	document := &yaml.Node{}
	if err := yaml.Unmarshal(input, document); err != nil {
		return localMCPPolicyDocument{}, fmt.Errorf("decode active sandbox policy: %w", err)
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return localMCPPolicyDocument{}, fmt.Errorf("active sandbox policy root must be a mapping")
	}
	policy := localMCPPolicyDocument{document: document, root: document.Content[0], localMCPIndex: -1}
	networkPoliciesIndex, err := yamlMappingKeyIndex(policy.root, "network_policies")
	if err != nil {
		return localMCPPolicyDocument{}, fmt.Errorf("active sandbox policy root: %w", err)
	}
	if networkPoliciesIndex >= 0 {
		policy.networkPolicies = policy.root.Content[networkPoliciesIndex+1]
		if policy.networkPolicies.Kind != yaml.MappingNode {
			return localMCPPolicyDocument{}, fmt.Errorf("active sandbox policy network_policies must be a mapping")
		}
		policy.localMCPIndex, err = yamlMappingKeyIndex(policy.networkPolicies, "allow_local_mcp")
		if err != nil {
			return localMCPPolicyDocument{}, fmt.Errorf("active sandbox policy network_policies: %w", err)
		}
	}
	return policy, nil
}

func (p *localMCPPolicyDocument) apply(endpoints []localmcp.NetworkEndpoint, allowedIP string) (bool, error) {
	if len(endpoints) == 0 {
		return p.removeLocalMCPPolicy(), nil
	}
	desiredNode := &yaml.Node{}
	if err := desiredNode.Encode(newLocalMCPNetworkPolicy(endpoints, allowedIP)); err != nil {
		return false, fmt.Errorf("encode active sandbox policy allow_local_mcp: %w", err)
	}
	if p.localMCPIndex >= 0 {
		equal, err := yamlNodesSemanticallyEqual(p.networkPolicies.Content[p.localMCPIndex+1], desiredNode)
		if err != nil {
			return false, fmt.Errorf("compare active sandbox policy allow_local_mcp: %w", err)
		}
		if equal {
			return false, nil
		}
		p.networkPolicies.Content[p.localMCPIndex+1] = desiredNode
		return true, nil
	}
	p.appendLocalMCPPolicy(desiredNode)
	return true, nil
}

func (p *localMCPPolicyDocument) removeLocalMCPPolicy() bool {
	if p.localMCPIndex < 0 {
		return false
	}
	p.networkPolicies.Content = append(p.networkPolicies.Content[:p.localMCPIndex], p.networkPolicies.Content[p.localMCPIndex+2:]...)
	return true
}

func (p *localMCPPolicyDocument) appendLocalMCPPolicy(desiredNode *yaml.Node) {
	if p.networkPolicies == nil {
		p.networkPolicies = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		p.root.Content = append(p.root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "network_policies"},
			p.networkPolicies,
		)
	}
	p.networkPolicies.Content = append(p.networkPolicies.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "allow_local_mcp"},
		desiredNode,
	)
}

func unchangedLocalMCPPolicyResult(input []byte, changed bool, err error) ([]byte, bool, error) {
	if err != nil {
		return nil, false, err
	}
	return input, changed, nil
}

func newLocalMCPNetworkPolicy(endpoints []localmcp.NetworkEndpoint, allowedIP string) networkPolicy {
	desiredEndpoints := make([]networkEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		ips := endpoint.AllowedIPs
		if endpoint.Host == localMCPHost {
			ips = nil
		} else if len(ips) == 0 {
			ips = []string{allowedIP}
		}
		desiredEndpoints = append(desiredEndpoints, networkEndpoint{
			Host:       endpoint.Host,
			AllowedIPs: canonicalMCPIPs(ips),
			Port:       endpoint.Port,
		})
	}
	desiredBinaries := make([]networkBinary, 0, len(localMCPClientBinaries))
	for _, path := range localMCPClientBinaries {
		desiredBinaries = append(desiredBinaries, networkBinary{Path: path})
	}
	return networkPolicy{
		Name:      "local-mcp",
		Endpoints: desiredEndpoints,
		Binaries:  desiredBinaries,
	}
}

func yamlMappingKeyIndex(mapping *yaml.Node, key string) (int, error) {
	index := -1
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Kind == yaml.ScalarNode && mapping.Content[i].Value == key {
			if index >= 0 {
				return -1, fmt.Errorf("duplicate key %q", key)
			}
			index = i
		}
	}
	return index, nil
}

func yamlNodesSemanticallyEqual(left, right *yaml.Node) (bool, error) {
	var leftValue, rightValue any
	if err := left.Decode(&leftValue); err != nil {
		return false, err
	}
	if err := right.Decode(&rightValue); err != nil {
		return false, err
	}
	return reflect.DeepEqual(leftValue, rightValue), nil
}
