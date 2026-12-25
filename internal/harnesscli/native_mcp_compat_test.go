// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxcfg"
	"ansy/oca/internal/sandboxpkg"
)

func nativeHelpProbe(args []string) bool {
	return len(args) >= 4 && slices.Equal(args[len(args)-4:], []string{"python3", "-m", "noca_agent", "--help"})
}

func nativeAgentHelp(supportsMCP bool) string {
	help := "options:\n  --config CONFIG\n  --state-dir STATE_DIR\n"
	if supportsMCP {
		help += "  --mcp-registry MCP_REGISTRY\n"
	}
	return help
}

type nativeCompatibilityRunner struct {
	help       map[string]string
	probes     map[string]int
	commands   [][]string
	probeError error
	probeExit  int
}

func (r *nativeCompatibilityRunner) Run(_ context.Context, args ...string) (openshell.Result, error) {
	if nativeHelpProbe(args) {
		r.probes[args[3]]++
		return openshell.Result{Stdout: r.help[args[3]], ExitCode: r.probeExit}, r.probeError
	}
	r.commands = append(r.commands, slices.Clone(args))
	command, _ := nativeTestCommand(args)
	if command == "status" {
		return nativeResponse(`{"status":"paused","query":"original"}`), nil
	}
	return nativeResponse(`{"events":[],"tool_count":4}`), nil
}

func nativeCompatibilityClient(help map[string]string) (*Client, *nativeCompatibilityRunner) {
	runner := &nativeCompatibilityRunner{help: help, probes: map[string]int{}}
	return &Client{AgentRuntime: sandboxpkg.RuntimeNative, Runtime: runner}, runner
}

func assertNativeCompatibilityArgv(t *testing.T, args []string, supported bool) {
	t.Helper()
	marker := slices.Index(args, "--")
	state := slices.Index(args, "--state-dir")
	if marker+1 < len(args) && args[marker+1] == "sh" {
		marker += 4
	}
	if marker < 0 || state < 0 || state+1 >= len(args) {
		t.Fatalf("invalid sandbox arguments: %v", args)
	}
	want := []string{"python3", "-m", "noca_agent", "--config", sandboxcfg.ConfigPath}
	if supported {
		want = append(want, "--mcp-registry", "/sandbox/.noca/mcp/servers.yaml")
	}
	want = append(want, "--state-dir", "/custom/runs")
	if !reflect.DeepEqual(args[marker+1:state+2], want) {
		t.Fatalf("native arguments=%v, want=%v", args[marker+1:state+2], want)
	}
}

func TestNativeCommandsIncludeMCPRegistryAndCacheSupportPerTarget(t *testing.T) {
	client, runner := nativeCompatibilityClient(map[string]string{
		"first": nativeAgentHelp(true), "second": nativeAgentHelp(true),
	})
	for _, target := range []string{"first", "second", "first", "second"} {
		if _, err := client.Status(t.Context(), target, "t1", "/custom/runs"); err != nil {
			t.Fatal(err)
		}
		if err := client.RespondDecision(t.Context(), target, "t1", "r1", "approve", "/custom/runs"); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(runner.probes, map[string]int{"first": 1, "second": 1}) {
		t.Fatalf("capability probes=%v", runner.probes)
	}
	for _, args := range runner.commands {
		assertNativeCompatibilityArgv(t, args, true)
	}
}

func TestNativeResumeRequiresMCPRegistrySupport(t *testing.T) {
	for _, supported := range []bool{false, true} {
		client, runner := nativeCompatibilityClient(map[string]string{"sandbox": nativeAgentHelp(supported)})
		argv, after, err := client.nativeStartArgs(t.Context(), "sandbox", "t1", "", "/custom/runs")
		if !supported {
			if err == nil || len(runner.commands) != 0 {
				t.Fatalf("expected rejection before dispatch when --mcp-registry is unsupported: %v", err)
			}
			continue
		}
		if err != nil || after != 0 {
			t.Fatalf("resume cursor=%d, error=%v", after, err)
		}
		assertNativeCompatibilityArgv(t, append([]string{"--"}, argv...), supported)
		if !slices.Equal(argv[len(argv)-3:], []string{"resume", "--task-id", "t1"}) {
			t.Fatalf("unexpected resume command: %v", argv)
		}
		if runner.probes["sandbox"] != 1 {
			t.Fatalf("capability probes=%v", runner.probes)
		}
	}
}

func TestNativeMCPCheckRejectsMissingRegistryOptionBeforeDispatch(t *testing.T) {
	client, runner := nativeCompatibilityClient(map[string]string{"sandbox": nativeAgentHelp(false)})
	_, err := client.CheckMCP(t.Context(), "sandbox", "math", 60)
	if err == nil || !strings.Contains(err.Error(), "recreate the sandbox") {
		t.Fatalf("error=%v", err)
	}
	if len(runner.commands) != 0 {
		t.Fatalf("unsupported MCP check was dispatched: %v", runner.commands)
	}
}

func TestNativeCapabilityProbeFailureDoesNotDispatchOrCache(t *testing.T) {
	client, runner := nativeCompatibilityClient(map[string]string{"sandbox": nativeAgentHelp(true)})
	runner.probeError = errors.New("sandbox unavailable")
	if _, err := client.Status(t.Context(), "sandbox", "t1", "/custom/runs"); !errors.Is(err, runner.probeError) {
		t.Fatalf("error=%v", err)
	}
	runner.probeError, runner.probeExit = nil, 1
	if _, err := client.Status(t.Context(), "sandbox", "t1", "/custom/runs"); err == nil {
		t.Fatal("expected an error for a nonzero help probe exit code")
	}
	if len(runner.commands) != 0 {
		t.Fatalf("command dispatched after failed probes: %v", runner.commands)
	}
	runner.probeExit = 0
	if _, err := client.Status(t.Context(), "sandbox", "t1", "/custom/runs"); err != nil {
		t.Fatal(err)
	}
	if runner.probes["sandbox"] != 3 {
		t.Fatalf("failed probe was cached: %v", runner.probes)
	}
}

func TestNativeMCPRegistryProbeRejectsOptionWithFileSuffix(t *testing.T) {
	client, runner := nativeCompatibilityClient(map[string]string{"sandbox": "options:\n  --mcp-registry-file MCP_REGISTRY_FILE\n"})
	if _, err := client.Status(t.Context(), "sandbox", "t1", "/custom/runs"); err == nil {
		t.Fatal("--mcp-registry-file incorrectly accepted as --mcp-registry")
	}
	if len(runner.commands) != 0 {
		t.Fatal("command dispatched without required --mcp-registry support")
	}
}
