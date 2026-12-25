// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"strings"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var protocolKeys = map[string]bool{
	"io.modelcontextprotocol/protocolVersion": true, "io.modelcontextprotocol/clientInfo": true,
	"io.modelcontextprotocol/clientCapabilities": true, "io.modelcontextprotocol/logLevel": true,
}

func fingerprint(s localmcp.RegistryServer) string {
	v := value{"execution_host": "auto", "summary": "MCP tools available through local search.", "url": nil, "command": nil, "relay": nil, "args": []any{}, "cwd": nil, "authorization": nil, "oauth": nil, "headers_env": value{}, "env_vars": value{}, "tool_usage": value{}}
	for k, str := range map[string]string{"execution_host": s.ExecutionHost, "summary": s.Summary, "url": s.URL, "command": s.Command, "cwd": s.Cwd, "authorization": s.Authorization} {
		if str != "" {
			v[k] = str
		}
	}
	for k, m := range map[string]map[string]string{"headers_env": s.HeadersEnv, "env_vars": s.EnvVars, "tool_usage": s.ToolUsage} {
		for n, val := range m {
			relay.Object(v[k])[n] = val
		}
	}
	bindCredentialReferences(v, s)
	for _, a := range s.Args {
		v["args"] = append(relay.Array(v["args"]), a)
	}
	if s.OAuth != nil {
		o := value{"client_id": nil, "scopes": []any{}, "callback_host": "127.0.0.1", "callback_port": s.OAuth.CallbackPort}
		if s.OAuth.ClientID != "" {
			o["client_id"] = s.OAuth.ClientID
		}
		if s.OAuth.CallbackHost != "" {
			o["callback_host"] = s.OAuth.CallbackHost
		}
		for _, scope := range s.OAuth.Scopes {
			o["scopes"] = append(relay.Array(o["scopes"]), scope)
		}
		v["oauth"] = o
	}
	return relay.Digest(v)
}

func bindCredentialReferences(v value, s localmcp.RegistryServer) {
	// Keep existing registrations compatible, while binding referenced credentials
	// to their exact generation so rotation invalidates prior approval scopes.
	if s.AuthorizationRef != "" {
		v["authorization_ref"] = s.AuthorizationRef
	}
	for k, m := range map[string]map[string]string{"headers_ref": s.HeadersRef, "env_ref": s.EnvRef} {
		if len(m) > 0 {
			v[k] = m
		}
	}
}

func registration(registry string, scope value, name string) (localmcp.RegistryServer, error) {
	reg, err := localmcp.LoadRegistry(registry)
	if err != nil {
		return localmcp.RegistryServer{}, err
	}
	s, ok := reg.Servers[name]
	if !ok || relay.Object(scope["servers"])[name] != fingerprint(s) {
		return s, relay.Failure("relay_scope_changed")
	}
	return s, nil
}
func catalogID(scope value, name string) string {
	return relay.Digest([]any{scope["target"], name, relay.Object(scope["servers"])[name]})
}

func schemaReferences(v any) error {
	switch x := v.(type) {
	case map[string]any:
		if err := localSchemaReferences(x); err != nil {
			return err
		}
		for _, child := range x {
			if err := schemaReferences(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range x {
			if err := schemaReferences(child); err != nil {
				return err
			}
		}
	}
	return nil
}
func localSchemaReferences(v value) error {
	for _, k := range []string{"$ref", "$dynamicRef", "$recursiveRef"} {
		if ref, ok := v[k]; ok && !strings.HasPrefix(relay.Text(ref), "#") {
			return relay.Failure("relay_schema_unsupported")
		}
	}
	return nil
}
func compileSchemaUncached(v any) (*jsonschema.Schema, error) {
	if relay.Object(v) == nil {
		return nil, relay.Failure("relay_schema_unsupported")
	}
	if err := schemaReferences(v); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("urn:noca:tool", v); err != nil {
		return nil, relay.Failure("relay_schema_unsupported")
	}
	s, err := c.Compile("urn:noca:tool")
	if err != nil {
		return nil, relay.Failure("relay_schema_unsupported")
	}
	return s, nil
}

func catalog(tx *relay.LedgerTx, scope value, name string, tools []any, metadata value) error {
	schemas := value{}
	for _, v := range tools {
		t := relay.Object(v)
		n := relay.Text(t["name"])
		if n == "" || relay.Object(t["inputSchema"]) == nil {
			return relay.Failure("relay_schema_unsupported")
		}
		if _, err := compileSchema(t["inputSchema"]); err != nil {
			return err
		}
		schemas[n] = t["inputSchema"]
	}
	protocol := value{}
	for k, v := range metadata {
		if protocolKeys[k] {
			protocol[k] = v
		}
	}
	return tx.Put("catalog", catalogID(scope, name), value{"tools": schemas, "protocol": protocol})
}

func callDescription(scope, cat value, name, tool string, arguments any) (value, error) {
	if cat == nil {
		return nil, relay.Failure("relay_catalog_unavailable")
	}
	schema := relay.Object(cat["tools"])[tool]
	if schema == nil {
		return nil, relay.Failure("relay_catalog_changed")
	}
	validator, err := compileSchema(schema)
	if err != nil {
		return nil, err
	}
	if err = validator.Validate(arguments); err != nil {
		return nil, relay.Failure("relay_arguments_invalid")
	}
	return value{"server": name, "registration": relay.Object(scope["servers"])[name], "method": "tools/call", "server_tool": tool, "schema": relay.Digest([]any{schema, cat["protocol"]}), "arguments": relay.Digest(arguments)}, nil
}

func prepare(tx *relay.LedgerTx, scopeID, requestID string, calls []any) (value, error) {
	scope, err := relay.ActiveScope(tx, scopeID, true)
	if err != nil {
		return nil, err
	}
	if scope["kind"] != "task" || len(calls) < 1 || len(calls) > 64 || requestID == "" {
		return nil, relay.Failure("relay_access_denied")
	}
	records, err := DescribeCalls(tx, scope, calls)
	if err != nil {
		return nil, err
	}
	return relay.PrepareBatch(tx, scope, requestID, records)
}

// DescribeCalls validates MCP calls for a shared relay approval batch.
func DescribeCalls(tx *relay.LedgerTx, scope value, calls []any) ([]any, error) {
	aliases, catalogs, err := catalogAliases(tx, scope)
	if err != nil {
		return nil, err
	}
	records := []any{}
	for _, item := range calls {
		call := relay.Object(item)

		pair, ok := aliases[relay.Text(call["tool"])]
		if !ok || !relay.ExactKeys(call, "call_id", "tool", "args", "step_id", "profile") || relay.Text(call["call_id"]) == "" {
			return nil, relay.Failure("relay_catalog_changed")
		}
		description, err := callDescription(scope, catalogs[pair[0]], pair[0], pair[1], call["args"])
		if err != nil {
			return nil, err
		}
		for k, v := range call {
			description[k] = v
		}
		records = append(records, description)
	}
	return records, nil
}

func catalogAliases(tx *relay.LedgerTx, scope value) (map[string][2]string, map[string]value, error) {
	catalogs := map[string]value{}
	aliases := map[string][2]string{}
	for name := range relay.Object(scope["servers"]) {
		cat, err := tx.Get("catalog", catalogID(scope, name))
		if err != nil {
			return nil, nil, err
		}
		catalogs[name] = cat
		for tool := range relay.Object(cat["tools"]) {
			alias := "mcp_" + name + "_" + tool
			if _, exists := aliases[alias]; exists {
				return nil, nil, relay.Failure("relay_catalog_changed")
			}
			aliases[alias] = [2]string{name, tool}
		}
	}
	return aliases, catalogs, nil
}
