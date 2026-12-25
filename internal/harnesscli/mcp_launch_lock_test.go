// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/internal/mcpbroker"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
	"github.com/gofrs/flock"
)

func TestFirstLinkedTaskCreatesPrivateLaunchLock(t *testing.T) {
	registry := filepath.Join(t.TempDir(), "fresh", "mcp", "servers.yaml")
	broker, err := mcpbroker.New(registry, true)
	if err != nil || broker == nil {
		t.Fatalf("linked broker: %v", err)
	}
	broker.VerifyRuntime = func(context.Context) error { return nil }
	bound := false
	broker.Control = func(_ context.Context, _ string, request map[string]any) (map[string]any, error) {
		assertLaunchLockHeld(t, registry+".launch.lock")
		bound = bound || request["op"] == "bind"
		return map[string]any{"scope": "scope", "broker_key": "public"}, nil
	}
	client := &Client{AgentRuntime: sandboxpkg.RuntimeNative, MCPBroker: broker,
		Runtime: nativeTestRunner(func(args []string) (openshell.Result, error) {
			command, _ := nativeTestCommand(args)
			if command == "list" {
				return nativeResponse(`{"tasks":[]}`), nil
			}
			return nativeResponse(`{"pid":123,"identity":{"scope":"scope","pid":123,"uid":10002}}`), nil
		})}
	pid, handled, err := client.launchWithBroker(t.Context(), "sandbox", "task", "", []string{"run", "--query", "check target"})
	if err != nil || !handled || pid != 123 || !bound {
		t.Fatalf("first linked launch: pid=%d handled=%v bound=%v err=%v", pid, handled, bound, err)
	}
	for name, mode := range map[string]os.FileMode{filepath.Dir(registry): 0o700, registry + ".launch.lock": 0o600} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("private launch state %s: info=%v err=%v", name, info, err)
		}
	}
	if _, err := os.Stat(registry); !os.IsNotExist(err) {
		t.Fatalf("launch unexpectedly created a registry: %v", err)
	}
}

func assertLaunchLockHeld(t *testing.T, path string) {
	t.Helper()
	contender := flock.New(path)
	locked, err := contender.TryLock()
	if locked {
		_ = contender.Unlock()
	}
	if err != nil || locked {
		t.Fatalf("launch must remain locked through binding: locked=%v err=%v", locked, err)
	}
}

func TestLaunchLockDirectoryFailureDoesNotDispatch(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(parent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &Client{MCPBroker: &mcpbroker.Client{Registry: filepath.Join(parent, "servers.yaml")},
		Runtime: nativeTestRunner(func([]string) (openshell.Result, error) {
			t.Fatal("must not dispatch without the launch lock")
			return openshell.Result{}, nil
		})}
	_, handled, err := client.launchWithBroker(t.Context(), "sandbox", "task", "", nil)
	if !handled || err == nil || !strings.Contains(err.Error(), "prepare MCP runtime launch lock") {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
}
