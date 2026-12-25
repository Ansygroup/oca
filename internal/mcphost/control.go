// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
)

// Hooks supplies MCP registration, authorization preparation, and sessions to the shared relay.
func Hooks() relay.Hooks {
	return relay.Hooks{Scope: scopeServers, Validate: func(registry string, scope value, name string) error {
		_, err := registration(registry, scope, name)
		return err
	}, Prepare: prepare, Session: upstreamSession}
}

func scopeServers(registry string, r, lease value) (value, error) {
	reg, err := localmcp.LoadRegistry(registry)
	if err != nil {
		return nil, err
	}
	selected := relay.Array(r["servers"])
	if len(selected) == 0 {
		selected = relay.Array(lease["servers"])
	}
	allowed := map[string]bool{}
	for _, n := range relay.Array(lease["servers"]) {
		allowed[relay.Text(n)] = true
	}
	servers := value{}
	for _, n := range selected {
		name := relay.Text(n)
		server, ok := reg.Servers[name]
		if !ok || !allowed[name] || !localmcp.HostExecution(server) {
			return nil, relay.Failure("relay_scope_changed")
		}
		servers[name] = fingerprint(server)
	}
	return servers, nil
}
