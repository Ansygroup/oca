// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package mcpbroker coordinates host-owned MCP permissions without exporting credentials.
package mcpbroker

import (
	"context"
	"errors"
	"strings"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"ansy/oca/internal/vmrelay"
)

type Client struct {
	Registry      string
	Servers       map[string]localmcp.RegistryServer
	VerifyRuntime func(context.Context) error
	// Control allows an embedded broker to be supplied by a trusted caller.
	Control func(context.Context, string, map[string]any) (map[string]any, error)
}

type Error = relay.Error

func New(registry string, linked ...bool) (*Client, error) {
	registered, err := localmcp.LoadRegistry(registry)
	if err != nil {
		return nil, err
	}
	servers := make(map[string]localmcp.RegistryServer)
	for name, server := range registered.Servers {
		if localmcp.HostExecution(server) {
			servers[name] = server
		}
	}
	if len(servers) == 0 && (len(linked) == 0 || !linked[0]) {
		return nil, nil
	}
	return &Client{Registry: registry, Servers: servers}, nil
}

func (c *Client) Run(ctx context.Context, request map[string]any) (map[string]any, error) {
	control := c.Control
	if control == nil {
		control = vmrelay.Control
	}
	return control(ctx, c.Registry, request)
}

func Unavailable(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Code == "mcp_relay_unavailable"
}

func (c *Client) Scope(ctx context.Context, target, task, kind, server string, approveTools *bool) (map[string]any, error) {
	request := map[string]any{"op": "scope", "target": target, "task": task, "kind": kind}
	if approveTools != nil {
		request["approve_tools"] = *approveTools
	}
	if server != "" {
		request["servers"] = []string{server}
	}
	result, err := c.Run(ctx, request)
	if err != nil {
		return nil, err
	}
	if c.VerifyRuntime == nil {
		return nil, errors.New("MCP runtime protection verifier is unavailable")
	}
	if err := c.VerifyRuntime(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) View(ctx context.Context, target, task, requestID string) (map[string]any, error) {
	value, err := c.Run(ctx, map[string]any{"op": "view", "target": target, "task": task, "request_id": requestID})
	if err != nil {
		return nil, err
	}
	batch, _ := value["batch"].(map[string]any)
	return batch, nil
}

func (c *Client) ProtectedCalls(calls []any) []any {
	var result []any
	for _, value := range calls {
		call, ok := value.(map[string]any)
		if !ok {
			continue
		}
		tool, _ := call["tool"].(string)
		if tool == "transfer_artifact" {
			result = append(result, call)
			continue
		}
		for name := range c.Servers {
			if strings.HasPrefix(tool, "mcp_"+name+"_") {
				result = append(result, call)
				break
			}
		}
	}
	return result
}
