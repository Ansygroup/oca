// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"ansy/oca/internal/sandboxpkg"
	"go.yaml.in/yaml/v3"
)

// patchOwnedNetworkPolicy replaces one owned block, retaining all other policy
// fields. A nil desired block removes only that key.
func patchOwnedNetworkPolicy(input []byte, key string, desired *yaml.Node) ([]byte, bool, error) {
	document, policies, err := decodeSandboxNetworkPolicies(input)
	if err != nil {
		return nil, false, err
	}
	index, err := yamlMappingKeyIndex(policies, key)
	if err != nil {
		return nil, false, err
	}
	if index < 0 && desired == nil {
		return input, false, nil
	}
	if index >= 0 && desired != nil {
		var old, next any
		if err := policies.Content[index+1].Decode(&old); err != nil {
			return nil, false, err
		}
		if err := desired.Decode(&next); err != nil {
			return nil, false, err
		}
		if reflect.DeepEqual(old, next) {
			return input, false, nil
		}
	}
	switch {
	case desired == nil:
		policies.Content = append(policies.Content[:index], policies.Content[index+2:]...)
	case index >= 0:
		policies.Content[index+1] = desired
	default:
		policies.Content = append(policies.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, desired)
	}
	data, err := yaml.Marshal(document)
	return data, err == nil, err
}

func applyOwnedNetworkPolicy(ctx context.Context, runtime ConfigRuntime, target string, before, after []byte) error {
	if err := applySandboxPolicy(ctx, runtime, target, after, "noca-policy-*.yaml"); err != nil {
		// A failed --wait can mean the candidate was accepted but could not
		// activate. Restore the previous complete policy while still locked.
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if rollback := applySandboxPolicy(recovery, runtime, target, before, "noca-policy-rollback-*.yaml"); rollback != nil {
			return errors.Join(err, fmt.Errorf("restore previous sandbox policy: %w", rollback))
		}
		return err
	}
	return nil
}

// ReconcileRouterPolicy repairs the current sandbox's router block under the
// same lock as VM/MCP edits. Creation already supplies this block in --policy.
func ReconcileRouterPolicy(ctx context.Context, runtime ConfigRuntime, target string) error {
	return withSandboxPolicyLock(ctx, target, func() error {
		files, err := sandboxpkg.EmbeddedFiles(sandboxpkg.PackageConfig{})
		if err != nil {
			return err
		}
		_, policies, err := decodeSandboxNetworkPolicies([]byte(files["policy.yaml"]))
		if err != nil {
			return err
		}
		const key = "noca_router"
		index, err := yamlMappingKeyIndex(policies, key)
		if err != nil || index < 0 {
			return fmt.Errorf("embedded router policy is missing or invalid")
		}
		result, err := runtime.Run(ctx, "policy", "get", target, "--base")
		if err != nil {
			return fmt.Errorf("read sandbox router policy: %w", err)
		}
		before := []byte(extractPolicyYAML(result.Stdout))
		after, changed, err := patchOwnedNetworkPolicy(before, key, policies.Content[index+1])
		if err != nil || !changed {
			return err
		}
		return applyOwnedNetworkPolicy(ctx, runtime, target, before, after)
	})
}
