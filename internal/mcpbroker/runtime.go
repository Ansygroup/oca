// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpbroker

import (
	"context"
	_ "embed" // Required by go:embed to include the runtime verification script.
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

//go:embed assets/verify_runtime.py
var runtimeCheck string

// VerifyRuntime uses the managed compute plane, bypassing workload-writable
// login startup files. An old image cannot attest to its own trustworthiness.
// The currently supported managed backend is Docker on any host OS.
func VerifyRuntime(ctx context.Context, dockerHost, instance, gateway, workspace string) error {
	if dockerHost == "" || instance == "" || gateway == "" || workspace == "" {
		return errors.New("MCP protected relay requires a managed compute identity")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := []string{"--host", dockerHost, "ps", "--filter", "label=openshell.ai/sandbox-id=" + instance,
		"--filter", "label=openshell.ai/sandbox-namespace=" + gateway,
		"--filter", "label=openshell.ai/sandbox-workspace=" + workspace, "--format", "{{.ID}}"}
	output, err := exec.CommandContext(ctx, "docker", args...).Output()
	containers := strings.Fields(string(output))
	if err != nil || len(containers) != 1 {
		return errors.New("cannot verify MCP runtime through the managed Docker compute plane")
	}
	output, err = exec.CommandContext(ctx, "docker", "--host", dockerHost, "exec", "--user", "0",
		containers[0], "/usr/local/bin/python3", "-I", "-S", "-c", runtimeCheck).Output()
	var result struct {
		Protected bool   `json:"protected"`
		Reason    string `json:"reason"`
	}
	if json.Unmarshal(output, &result) == nil && !result.Protected && result.Reason != "" {
		// The reason is the first writable runtime path, which tells the operator what to rebuild.
		return fmt.Errorf("MCP runtime is not protected (writable: %s); rebuild the sandbox with the matching agent image and immutable runtime files", result.Reason)
	}
	if err != nil || !result.Protected {
		return errors.New("MCP runtime is not protected; rebuild the sandbox with the matching agent image and immutable runtime files")
	}
	return nil
}
