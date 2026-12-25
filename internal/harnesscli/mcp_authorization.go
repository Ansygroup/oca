// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"ansy/oca/internal/mcpbroker"
	"ansy/oca/internal/sandboxcfg"
	"github.com/gofrs/flock"
)

func (c *Client) protectedLaunch(ctx context.Context, target, taskID, runsDir, operation, query, server string) (int, string, error) {
	kind := "task"
	logPath := nativeLogPath(taskID, runsDir)
	if operation == "mcp-check" {
		kind = "discovery"
		// Discovery must not populate an uninitialized task store. Its lost-DB
		// guard rejects nonempty state directories without tasks.sqlite3.
		logPath = path.Join("/sandbox/logs/mcp-check", taskID+".log")
	}
	var policy *bool
	if operation == "run" {
		policy = &c.ApproveTools
	}
	scope, err := c.MCPBroker.Scope(ctx, target, taskID, kind, server, policy)
	if err != nil {
		return 0, "", err
	}
	scopeID, ok := scope["scope"].(string)
	if !ok {
		return 0, "", errors.New("invalid MCP scope response")
	}
	key, ok := scope["broker_key"].(string)
	if !ok {
		return 0, "", errors.New("invalid MCP broker public key")
	}
	args := []string{"--config", sandboxcfg.ConfigPath, "--mcp-registry", "/sandbox/.noca/mcp/servers.yaml", "--state-dir", normalizeRunsDir(runsDir),
		"secure-launch", "--scope-id", scopeID, "--broker-key", key, "--operation", operation, "--task-id", taskID, "--log-file", logPath}
	if operation == "run" && scope["approve_tools"] == true {
		args = append(args, "--approve-tools")
	}
	if query != "" {
		args = append(args, "--query", query)
	}
	if server != "" {
		args = append(args, "--server", server)
	}
	argv := []string{"sandbox", "exec", "-n", target, noTTYFlag, timeoutFlag, "30", "--", "sh", "-c",
		nativeEnvironmentPrefix + `exec /usr/bin/env -u LD_PRELOAD -u LD_LIBRARY_PATH -u LD_AUDIT -u PYTHONHOME -u PYTHONPATH /usr/local/bin/python3 -I -m noca_agent "$@"`, "noca-protected"}
	result, err := c.Runtime.Run(ctx, append(argv, args...)...)
	if err != nil {
		return 0, "", err
	}
	return c.bindProtectedLaunch(ctx, scopeID, result.Stdout)
}

func (c *Client) bindProtectedLaunch(ctx context.Context, scopeID, stdout string) (int, string, error) {
	var envelope struct {
		OK   bool `json:"ok"`
		Data struct {
			Identity map[string]any `json:"identity"`
			PID      int            `json:"pid"`
		} `json:"data"`
		Error *nativeError `json:"error"`
	}
	if decodeNativeJSON([]byte(stdout), &envelope) != nil {
		return 0, "", errors.New("invalid protected agent launch response; update the sandbox image")
	}
	if !envelope.OK {
		if envelope.Error != nil {
			return 0, "", envelope.Error
		}
		return 0, "", errors.New("protected agent launch failed")
	}
	if envelope.Data.PID <= 0 || envelope.Data.Identity["scope"] != scopeID {
		return 0, "", errors.New("invalid runtime identity")
	}
	if _, err := c.MCPBroker.Run(ctx, map[string]any{"op": "bind", "identity": envelope.Data.Identity}); err != nil {
		return 0, "", err
	}
	return envelope.Data.PID, scopeID, nil
}

func (c *Client) protectedCheck(ctx context.Context, target, server string, timeout int) (json.RawMessage, error) {
	taskID := fmt.Sprintf("mcp-check-%d", time.Now().UnixNano())
	_, scope, err := c.protectedLaunch(ctx, target, taskID, "", "mcp-check", "", server)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	for {
		value, err := c.MCPBroker.Run(ctx, map[string]any{"op": "outcome", "scope": scope})
		if err != nil {
			return nil, err
		}
		if outcome, ok := value["outcome"].(map[string]any); ok && outcome != nil {
			if outcome["ok"] != true {
				return nil, fmt.Errorf("MCP check: %v", outcome["error"])
			}
			return json.Marshal(outcome["data"])
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (c *Client) approveMCP(ctx context.Context, target, taskID, requestID, decision, runsDir string) error {
	result, err := c.nativeExec(ctx, target, 30, runsDir, "status", taskIDFlag, taskID)
	if err != nil {
		return err
	}
	var task map[string]any
	if decodeNativeJSON([]byte(result.Stdout), &task) != nil {
		return errors.New("invalid task approval state")
	}
	for _, value := range sliceValue(task["requests"]) {
		request, ok := value.(map[string]any)
		if !ok || request["id"] != requestID {
			continue
		}
		payload, _ := request["payload"].(map[string]any)
		calls := c.MCPBroker.ProtectedCalls(sliceValue(payload["approvals"]))
		batch, err := c.MCPBroker.View(ctx, target, taskID, requestID)
		if err != nil {
			return err
		}
		if len(calls) == 0 && batch == nil {
			return nil
		}
		_, err = c.MCPBroker.Run(ctx, map[string]any{"op": "decide", "target": target, "task": taskID,
			"request_id": requestID, "decision": decision, "calls": calls})
		return err
	}
	return errors.New("approval request not found")
}

// Preserve integer/float spelling and large integers across the native broker
// boundary. Both types are part of signed requests and exact approval hashes.
func decodeNativeJSON(raw []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("invalid trailing JSON")
	}
	return nil
}

func (c *Client) authoritativeMCP(ctx context.Context, target, taskID string, task map[string]any) error {
	if c.MCPBroker == nil {
		return nil
	}
	for _, value := range sliceValue(task["requests"]) {
		request, ok := value.(map[string]any)
		if !ok || request["status"] != "pending" {
			continue
		}
		if err := c.authoritativeMCPRequest(ctx, target, taskID, request); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) authoritativeMCPRequest(ctx context.Context, target, taskID string, request map[string]any) error {
	payload, _ := request["payload"].(map[string]any)
	if payload == nil {
		payload = make(map[string]any)
		request["payload"] = payload
	}
	calls := sliceValue(payload["approvals"])
	batch, err := c.MCPBroker.View(ctx, target, taskID, fmt.Sprint(request["id"]))
	if err != nil {
		return err
	}
	if batch == nil {
		if len(c.MCPBroker.ProtectedCalls(calls)) != 0 {
			request["host_verified"] = false
		}
		return nil
	}
	canonical, err := hostApprovalCalls(batch)
	if err != nil {
		return err
	}
	presented, _ := json.Marshal(c.MCPBroker.ProtectedCalls(calls))
	expected, _ := json.Marshal(canonical)
	request["host_verified"] = string(presented) == string(expected)
	var display []any
	for _, value := range calls {
		if len(c.MCPBroker.ProtectedCalls([]any{value})) == 0 {
			display = append(display, value)
		}
	}
	payload["approvals"] = append(display, canonical...)
	payload["question"] = "Approve or deny the listed calls; MCP call details are supplied by the host broker."
	return nil
}

func hostApprovalCalls(batch map[string]any) ([]any, error) {
	var calls []any
	for _, value := range sliceValue(batch["calls"]) {
		call, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("invalid host MCP approval")
		}
		projected := make(map[string]any)
		for _, field := range []string{"call_id", "tool", "args", "step_id", "profile"} {
			projected[field] = call[field]
		}
		calls = append(calls, projected)
	}
	return calls, nil
}

// Serialize each trusted launch through binding; a second CLI cannot rotate a
// live runtime identity between its public bootstrap and host registration.
func (c *Client) launchWithBroker(ctx context.Context, target, taskID, runsDir string, argv []string) (int, bool, error) {
	if c.MCPBroker == nil {
		return 0, false, nil
	}
	// A linked VM needs a broker even before the user registers any MCP
	// servers, so the registry directory may not exist on the first launch.
	if err := os.MkdirAll(filepath.Dir(c.MCPBroker.Registry), 0o700); err != nil {
		return 0, true, fmt.Errorf("prepare MCP runtime launch lock: %w", err)
	}
	lock := flock.New(c.MCPBroker.Registry+".launch.lock", flock.SetPermissions(0o600))
	locked, err := lock.TryLockContext(ctx, 100*time.Millisecond)
	if err != nil || !locked {
		return 0, true, errors.New("could not lock MCP runtime launch")
	}
	defer func() { _ = lock.Unlock() }()
	if err := c.rejectConflictingActiveTask(ctx, target, taskID, runsDir); err != nil {
		return 0, true, err
	}
	operation, query := "resume", ""
	for index, argument := range argv {
		if argument == "run" {
			operation = "run"
		}
		if argument == "--query" && index+1 < len(argv) {
			query = argv[index+1]
		}
	}
	pid, _, err := c.protectedLaunch(ctx, target, taskID, runsDir, operation, query, "")
	if mcpbroker.Unavailable(err) {
		return 0, false, nil
	}
	return pid, true, err
}
