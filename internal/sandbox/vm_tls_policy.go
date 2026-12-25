// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

var vmTLSServicePorts = []int{8000, 8001, 8002}

func decodeSandboxNetworkPolicies(input []byte) (*yaml.Node, *yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(input, &document); err != nil {
		return nil, nil, fmt.Errorf("decode active sandbox policy: %w", err)
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("active sandbox policy root must be a mapping")
	}
	root := document.Content[0]
	index, err := yamlMappingKeyIndex(root, "network_policies")
	if err != nil {
		return nil, nil, fmt.Errorf("active sandbox policy root: %w", err)
	}
	if index < 0 {
		return nil, nil, fmt.Errorf("active sandbox policy has no network_policies")
	}
	networkPolicies := root.Content[index+1]
	if networkPolicies.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("active sandbox policy network_policies must be a mapping")
	}
	return &document, networkPolicies, nil
}

func applySandboxPolicy(ctx context.Context, runtime ConfigRuntime, sandboxID string, policy []byte, tempPattern string) error {
	policyFile, err := os.CreateTemp("", tempPattern)
	if err != nil {
		return fmt.Errorf("create temporary policy: %w", err)
	}
	policyPath := policyFile.Name()
	defer func() {
		_ = os.Remove(policyPath)
	}()

	if _, err := policyFile.Write(policy); err != nil {
		_ = policyFile.Close()
		return fmt.Errorf("write temporary policy: %w", err)
	}
	if err := policyFile.Close(); err != nil {
		return fmt.Errorf("close temporary policy: %w", err)
	}
	if _, err := runtime.Run(ctx, "policy", "set", "--policy", policyPath, "--wait", sandboxID); err != nil {
		return err
	}
	return nil
}

// updateVMPolicy edits only NOCA's VM block. The caller holds the sandbox
// policy lock. End-to-end service TLS cannot carry REST inspection rules.
func updateVMPolicy(ctx context.Context, runtime ConfigRuntime, sandboxID, host string, enabled bool) error {
	result, err := runtime.Run(ctx, "policy", "get", sandboxID, "--base")
	if err != nil {
		return fmt.Errorf("read VM policy: %w", err)
	}
	before := []byte(extractPolicyYAML(result.Stdout))
	var desired *yaml.Node
	if enabled {
		policy := networkPolicy{Name: "noca_vm_services"}
		for _, port := range vmTLSServicePorts {
			policy.Endpoints = append(policy.Endpoints, networkEndpoint{Host: host, Port: port, TLS: "skip"})
		}
		for _, binary := range vmPolicyBinaries {
			policy.Binaries = append(policy.Binaries, networkBinary{Path: binary})
		}
		desired = &yaml.Node{}
		if err := desired.Encode(policy); err != nil {
			return err
		}
	}
	after, changed, err := patchOwnedNetworkPolicy(before, "noca_vm_services", desired)
	if err != nil || !changed {
		return err
	}
	return applyOwnedNetworkPolicy(ctx, runtime, sandboxID, before, after)
}
