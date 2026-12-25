// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"ansy/oca/internal/mcphost"
	"ansy/oca/internal/relay"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPCheckUsesNativeHostClient(t *testing.T) {
	registry := filepath.Join(t.TempDir(), "servers.yaml")
	previous := checkHostMCP
	t.Cleanup(func() { checkHostMCP = previous })
	checkHostMCP = func(ctx context.Context, path, name string, options mcphost.ConnectOptions) (map[string]any, error) {
		if path != registry || name != "custom" || options.Interactive {
			t.Fatal("invalid native check options")
		}
		return map[string]any{"server": name, "tool_count": 4}, nil
	}
	out, err := runMCPTestCommand(t, newMCPCheckCommand(), registry, "custom")
	if err != nil || !strings.Contains(out, `"tool_count": 4`) {
		t.Fatalf("output=%s error=%v", out, err)
	}
}

func TestMCPCheckPreservesSafeErrorCode(t *testing.T) {
	previous := checkHostMCP
	t.Cleanup(func() { checkHostMCP = previous })
	checkHostMCP = func(context.Context, string, string, mcphost.ConnectOptions) (map[string]any, error) {
		return nil, &relay.Error{Code: "mcp_auth_required"}
	}
	_, err := runMCPTestCommand(t, newMCPCheckCommand(), filepath.Join(t.TempDir(), "servers.yaml"), "custom")
	if err == nil || !strings.Contains(err.Error(), "mcp_auth_required") {
		t.Fatalf("error=%v", err)
	}
}

func TestMCPCheckRejectsRemovedAgentCommandFlag(t *testing.T) {
	_, err := runMCPTestCommand(t, newMCPCheckCommand(), filepath.Join(t.TempDir(), "servers.yaml"), "custom", "--agent-command", "old-agent")
	if err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("error=%v", err)
	}
}
