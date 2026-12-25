// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"sort"
	"strings"

	"ansy/oca/internal/config"
	"ansy/oca/internal/localmcp"
	"github.com/spf13/cobra"
)

type mcpAddOptions struct {
	server                            localmcp.RegistryServer
	headerRefs, envRefs               []string
	headerCredentials, envCredentials []string
	replace, oauth                    bool
	oauthConfig                       localmcp.OAuthConfig
}

func newMCPAddCommand() *cobra.Command {
	var options mcpAddOptions
	command := &cobra.Command{
		Use:   "add <name> [-- <stdio arguments...>]",
		Short: "Register an MCP server with a short capability summary",
		Args:  cobra.MinimumNArgs(1),
		RunE:  options.run,
	}
	command.Flags().StringVar(&options.server.URL, "url", "", "Streamable HTTP URL (or an SSE URL ending in /sse)")
	command.Flags().StringVar(&options.server.Command, "command", "", "Stdio executable available on the agent host")
	command.Flags().StringVar(&options.server.Cwd, "cwd", "", "Stdio working directory on the agent host")
	command.Flags().StringVar(&options.server.Summary, "summary", "", "Capability summary included in context, up to 600 characters")
	command.Flags().StringVar(&options.server.ExecutionHost, "execution-host", "auto", "Execution location: auto keeps credentials/loopback servers on host; host or agent overrides")
	command.Flags().StringArrayVar(&options.headerRefs, "header-env", nil, "HTTP HEADER=ENV_VAR reference; repeatable")
	command.Flags().StringArrayVar(&options.envRefs, "env-var", nil, "Stdio KEY=ENV_VAR reference; repeatable")
	command.Flags().StringVar(&options.server.AuthorizationRef, "authorization-ref", "", "Saved complete Authorization header reference; resolved only on the host")
	command.Flags().StringArrayVar(&options.headerCredentials, "header-ref", nil, "HTTP HEADER=CREDENTIAL_REFERENCE; repeatable")
	command.Flags().StringArrayVar(&options.envCredentials, "env-ref", nil, "Stdio KEY=CREDENTIAL_REFERENCE; repeatable")
	command.Flags().BoolVar(&options.replace, "replace", false, "Replace an existing registration")
	command.Flags().BoolVar(&options.oauth, "oauth", false, "Use MCP OAuth authentication (login runs on this host)")
	command.Flags().StringVar(&options.oauthConfig.ClientID, "oauth-client-id", "", "Approved pre-registered OAuth client ID; otherwise use dynamic registration")
	command.Flags().StringArrayVar(&options.oauthConfig.Scopes, "oauth-scope", nil, "OAuth scope to request; repeatable")
	command.Flags().IntVar(&options.oauthConfig.CallbackPort, "oauth-callback-port", 0, "Loopback callback port; 0 chooses an available port")
	command.Flags().StringVar(&options.oauthConfig.CallbackHost, "oauth-callback-host", "", "Loopback callback host: localhost, 127.0.0.1 or ::1")
	return command
}

func (options *mcpAddOptions) run(cmd *cobra.Command, args []string) error {
	options.server.Args = args[1:]
	if options.oauth || cmd.Flags().Changed("oauth-client-id") || cmd.Flags().Changed("oauth-scope") || cmd.Flags().Changed("oauth-callback-port") || cmd.Flags().Changed("oauth-callback-host") {
		options.server.OAuth = &options.oauthConfig
	}
	var err error
	options.server.HeadersEnv, err = mcpReferences(options.headerRefs)
	if err != nil {
		return err
	}
	options.server.EnvVars, err = mcpReferences(options.envRefs)
	if err != nil {
		return err
	}
	options.server.HeadersRef, err = mcpReferences(options.headerCredentials)
	if err != nil {
		return err
	}
	options.server.EnvRef, err = mcpReferences(options.envCredentials)
	if err != nil {
		return err
	}
	options.server.Summary = strings.TrimSpace(options.server.Summary)
	if options.server.Summary == "" {
		return fmt.Errorf("--summary must describe the server's core capabilities")
	}
	registry, path, err := mcpRegistry(cmd)
	if err != nil {
		return err
	}
	if _, exists := registry.Servers[args[0]]; exists && !options.replace {
		return fmt.Errorf("MCP server %q already exists; use --replace to update it", args[0])
	}
	registry.Servers[args[0]] = options.server
	if _, err := localmcp.NetworkEndpoints(registry); err != nil {
		return err
	}
	if err := localmcp.SaveRegistry(path, registry); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "MCP server %q registered. Run noca sandbox mcp sync <target> for an existing sandbox.\n", args[0])
	return err
}

func mcpReferences(values []string) (map[string]string, error) {
	result := map[string]string{}
	for _, value := range values {
		key, variable, ok := strings.Cut(value, "=")
		if !ok || key == "" || variable == "" {
			return nil, fmt.Errorf("expected KEY=REFERENCE")
		}
		if _, exists := result[key]; exists {
			return nil, fmt.Errorf("duplicate reference key")
		}
		result[key] = variable
	}
	return result, nil
}

func mcpRegistry(cmd *cobra.Command) (localmcp.Registry, string, error) {
	path, _ := cmd.Flags().GetString("registry")
	if path == "" {
		path = config.MCPServersRegistryPath()
	}
	registry, err := localmcp.LoadRegistry(path)
	return registry, path, err
}

func newMCPListCommand() *cobra.Command {
	return &cobra.Command{Use: "list", Short: "List registered MCP servers without connecting", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, _, err := mcpRegistry(cmd)
			if err != nil {
				return err
			}
			names := make([]string, 0, len(registry.Servers))
			for name := range registry.Servers {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				server := registry.Servers[name]
				transport := "http"
				if server.Command != "" {
					transport = "stdio"
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", name, transport, server.Summary); err != nil {
					return err
				}
			}
			return nil
		}}
}

func newMCPRemoveCommand() *cobra.Command {
	return &cobra.Command{Use: "remove <name>", Short: "Remove an MCP registration", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, path, err := mcpRegistry(cmd)
			if err != nil {
				return err
			}
			if _, exists := registry.Servers[args[0]]; !exists {
				return fmt.Errorf("MCP server %q is not registered", args[0])
			}
			delete(registry.Servers, args[0])
			if err := localmcp.SaveRegistry(path, registry); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "MCP server %q removed. Sync existing sandboxes to apply the change.\n", args[0])
			return err
		}}
}

func init() {
	mcpCmd.AddCommand(newMCPRelayCommand())
	// Each command can select its own registry path.
	for _, command := range []*cobra.Command{newMCPAddCommand(), newMCPListCommand(), newMCPRemoveCommand(), newMCPCheckCommand(), newMCPLoginCommand(), newMCPLogoutCommand()} {
		command.Flags().String("registry", "", "Registry path (defaults to ~/.noca/mcp/servers.yaml)")
		mcpCmd.AddCommand(command)
	}
}
