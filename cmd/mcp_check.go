// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"ansy/oca/internal/mcphost"
	"time"

	"ansy/oca/internal/config"
	"github.com/spf13/cobra"
)

var checkHostMCP = mcphost.Check
var logoutHostMCP = mcphost.Logout

type mcpCheckOptions struct {
	target  string
	timeout int
}

func newMCPCheckCommand() *cobra.Command {
	var options mcpCheckOptions
	command := &cobra.Command{
		Use: "check <name>", Short: "Check one MCP connection and catalog without a model or tool call", Args: cobra.ExactArgs(1),
		RunE: options.run,
	}
	command.Flags().StringVar(&options.target, "sandbox", "", "Check on a native-agent sandbox using its synced registry")
	command.Flags().IntVar(&options.timeout, "timeout", 60, "Connection-check timeout in seconds, 1..300")
	return command
}

func (options *mcpCheckOptions) run(cmd *cobra.Command, args []string) error {
	if options.timeout < 1 || options.timeout > 300 {
		return fmt.Errorf("--timeout must be between 1 and 300 seconds")
	}
	if options.target != "" {
		return options.checkSandbox(cmd, args[0])
	}
	registry, _ := cmd.Flags().GetString("registry")
	if registry == "" {
		registry = config.MCPServersRegistryPath()
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(options.timeout)*time.Second)
	defer cancel()
	data, err := checkHostMCP(ctx, registry, args[0], mcphost.ConnectOptions{})
	if err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), data)
}

func (options *mcpCheckOptions) checkSandbox(cmd *cobra.Command, server string) error {
	if cmd.Flags().Changed("registry") {
		return fmt.Errorf("--sandbox uses the synced registry and installed agent; omit --registry")
	}
	client, err := newHarnessClient(options.target)
	if err != nil {
		return err
	}
	raw, err := client.CheckMCP(cmd.Context(), options.target, server, options.timeout)
	if err != nil {
		return err
	}
	return writeJSONPayload(cmd.OutOrStdout(), raw)
}
