// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpbroker

import (
	"os"
	"path/filepath"
	"testing"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
)

func TestNativeBrokerIgnoresLegacyAgentCommand(t *testing.T) {
	t.Cleanup(relay.SetCredentialStorageForTesting(false))
	t.Setenv("PATH", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(dir, "servers.yaml")
	if err := localmcp.SaveRegistry(registry, localmcp.Registry{Servers: map[string]localmcp.RegistryServer{
		"docs": {URL: "http://localhost/mcp", ExecutionHost: "host"},
	}}); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(dir, "relay-control")
	if err := os.Mkdir(control, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "command.json"), []byte("invalid legacy descriptor"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := New(registry)
	if err != nil || client == nil {
		t.Fatalf("new broker: %v", err)
	}
	result, err := client.Run(t.Context(), map[string]any{"op": "audit", "target": "sandbox", "task": "task"})
	if err != nil || len(result["calls"].([]any)) != 0 {
		t.Fatalf("native control failed without host executables: %v, %v", result, err)
	}
}
