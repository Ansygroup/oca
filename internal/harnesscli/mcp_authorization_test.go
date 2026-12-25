// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/mcpbroker"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
)

func TestProtectedDiscoveryLogsDoNotPopulateTaskStore(t *testing.T) {
	for _, tc := range []struct {
		operation string
		logPath   string
	}{
		{operation: "mcp-check", logPath: "/sandbox/logs/mcp-check/task.log"},
		{operation: "run", logPath: nativeLogPath("task", "/custom/task-store")},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			client := &Client{MCPBroker: &mcpbroker.Client{Registry: "registry", Control: func(_ context.Context, _ string, request map[string]any) (map[string]any, error) {
				assertNativeIdentityNumbers(t, request)
				return map[string]any{"scope": "scope", "broker_key": "public"}, nil
			},
				VerifyRuntime: func(context.Context) error { return nil }}}
			var launchArgs []string
			client.Runtime = nativeTestRunner(func(args []string) (openshell.Result, error) {
				launchArgs = args
				return nativeResponse(`{"pid":123,"identity":{"scope":"scope","pid":123,"uid":10002}}`), nil
			})
			if _, _, err := client.protectedLaunch(t.Context(), "sandbox", "task", "/custom/task-store", tc.operation, "query", "math"); err != nil {
				t.Fatal(err)
			}
			logIndex := slices.Index(launchArgs, "--log-file")
			if logIndex < 0 || logIndex+1 >= len(launchArgs) {
				t.Fatalf("launch arguments have no log path: %v", launchArgs)
			}
			if log := launchArgs[logIndex+1]; log != tc.logPath {
				t.Fatalf("log=%q, want %q; discovery logs would make a fresh store look like a lost database", log, tc.logPath)
			}
		})
	}
}

func assertNativeIdentityNumbers(t *testing.T, request map[string]any) {
	t.Helper()
	if request["op"] != "bind" {
		return
	}
	identity := request["identity"].(map[string]any)
	if identity["pid"] != json.Number("123") || identity["uid"] != json.Number("10002") {
		t.Fatal("runtime identity lost integer types")
	}
}

func TestProtectedCheckWaitsForPendingOutcome(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			polls := 0
			client := &Client{MCPBroker: &mcpbroker.Client{
				Control:       pendingOutcomeControl(t, &polls, failed),
				VerifyRuntime: func(context.Context) error { return nil },
			}}
			client.Runtime = nativeTestRunner(func([]string) (openshell.Result, error) {
				return nativeResponse(`{"pid":123,"identity":{"scope":"scope","pid":123,"uid":10002}}`), nil
			})
			data, err := client.protectedCheck(t.Context(), "sandbox", "blender", 2)
			if polls != 2 {
				t.Fatalf("polled %d times; pending result was not awaited", polls)
			}
			if failed {
				if err == nil || !strings.Contains(err.Error(), "mcp_auth_required") {
					t.Fatalf("lost actual failure: %v", err)
				}
			} else if err != nil || string(data) != `{"tool_count":26}` {
				t.Fatalf("data=%s err=%v", data, err)
			}
		})
	}
}

func pendingOutcomeControl(t *testing.T, polls *int, failed bool) func(context.Context, string, map[string]any) (map[string]any, error) {
	t.Helper()
	return func(_ context.Context, _ string, request map[string]any) (map[string]any, error) {
		switch request["op"] {
		case "scope":
			return map[string]any{"scope": "scope", "broker_key": "public"}, nil
		case "bind":
			return map[string]any{"bound": true}, nil
		case "outcome":
			*polls++
			if *polls == 1 {
				return map[string]any{"outcome": map[string]any(nil)}, nil
			}
			if failed {
				return map[string]any{"outcome": map[string]any{"ok": false, "error": "mcp_auth_required"}}, nil
			}
			return map[string]any{"outcome": map[string]any{"ok": true, "data": map[string]any{"tool_count": 26}}}, nil
		default:
			t.Fatalf("unexpected broker operation: %v", request["op"])
			return nil, nil
		}
	}
}

func TestMCPApprovalPreservesSignedNumbers(t *testing.T) {
	decided := false
	client := &Client{AgentRuntime: sandboxpkg.RuntimeNative, MCPBroker: &mcpbroker.Client{
		Registry: "registry", Servers: map[string]localmcp.RegistryServer{"math": {}},
		Control: func(_ context.Context, _ string, request map[string]any) (map[string]any, error) {
			if request["op"] == "decide" {
				decided = true
				calls := request["calls"].([]any)
				args := calls[0].(map[string]any)["args"].(map[string]any)
				for k, want := range map[string]json.Number{"integer": "1", "float": "1.0", "large": "9007199254740993"} {
					if args[k] != want {
						t.Errorf("%s = %v (%T), want %s", k, args[k], args[k], want)
					}
				}
			}
			return map[string]any{}, nil
		},
	}}
	client.Runtime = nativeTestRunner(func(args []string) (openshell.Result, error) {
		if nativeHelpProbe(args) {
			return openshell.Result{Stdout: nativeAgentHelp(true)}, nil
		}
		return nativeResponse(`{"requests":[{"id":"request","payload":{"approvals":[{"tool":"mcp_math_add","args":{"integer":1,"float":1.0,"large":9007199254740993}}]}}]}`), nil
	})
	if err := client.approveMCP(t.Context(), "sandbox", "task", "request", "approve", ""); err != nil {
		t.Fatal(err)
	}
	if !decided {
		t.Fatal("approval did not reach the native broker")
	}
}

func TestMCPApprovalDisplayComesFromHostEvenWhenSandboxEditsOrOmitsCalls(t *testing.T) {
	canonical := map[string]any{"call_id": "logical-call", "tool": "mcp_math_add", "args": map[string]any{"a": float64(19), "b": float64(23)}, "step_id": "step", "profile": "terminal_use"}
	client := &Client{MCPBroker: &mcpbroker.Client{Registry: "registry", Servers: map[string]localmcp.RegistryServer{"math": {}}, Control: func(context.Context, string, map[string]any) (map[string]any, error) {
		return map[string]any{"batch": map[string]any{"calls": []any{canonical}}}, nil
	}}}
	for _, approvals := range []any{
		[]any{map[string]any{"call_id": "logical-call", "tool": "mcp_math_add", "args": map[string]any{"a": 1, "b": 99}, "step_id": "step", "profile": "terminal_use"}},
		[]any{},
		nil,
	} {
		payload := map[string]any{"approvals": approvals, "question": "Forged approval explanation"}
		request := map[string]any{"id": "approval", "status": "pending", "payload": payload}
		if approvals == nil {
			request["payload"] = nil
		}
		task := map[string]any{"requests": []any{request}}
		if err := client.authoritativeMCP(t.Context(), "sandbox", "task", task); err != nil {
			t.Fatal(err)
		}
		if request["host_verified"] != false {
			t.Fatal("tampered state marked verified")
		}
		payload = request["payload"].(map[string]any)
		actual, _ := json.Marshal(payload["approvals"])
		expected, _ := json.Marshal([]any{canonical})
		if string(actual) != string(expected) {
			t.Fatalf("display must use complete host proposal: %s", actual)
		}
		if payload["question"] == "Forged approval explanation" {
			t.Fatal("untrusted approval explanation retained")
		}
	}
}

func TestProtectedLaunchCarriesTaskApprovalPolicy(t *testing.T) {
	for _, operation := range []string{"run", "resume", "mcp-check"} {
		for _, approve := range []bool{false, true} {
			t.Run(operation+fmt.Sprint(approve), func(t *testing.T) {
				client := &Client{ApproveTools: approve, MCPBroker: &mcpbroker.Client{
					VerifyRuntime: func(context.Context) error { return nil },
					Control:       approvalScopeControl(t, operation, approve),
				}}
				client.Runtime = nativeTestRunner(func(args []string) (openshell.Result, error) {
					if slices.Contains(args, "--approve-tools") != (operation == "run" && approve) {
						t.Fatalf("launch args=%v", args)
					}
					return nativeResponse(`{"pid":123,"identity":{"scope":"scope","pid":123,"uid":10002}}`), nil
				})
				if _, _, err := client.protectedLaunch(t.Context(), "sandbox", "task", "", operation, "query", ""); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func approvalScopeControl(t *testing.T, operation string, approve bool) func(context.Context, string, map[string]any) (map[string]any, error) {
	t.Helper()
	return func(_ context.Context, _ string, r map[string]any) (map[string]any, error) {
		if r["op"] != "scope" {
			return map[string]any{}, nil
		}
		policy, present := r["approve_tools"]
		if present != (operation == "run") || present && policy != approve {
			t.Fatalf("scope policy=%v", r)
		}
		return map[string]any{"scope": "scope", "broker_key": "public", "approve_tools": approve}, nil
	}
}
