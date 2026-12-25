// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/sandboxpkg"
	"ansy/oca/internal/vmrelay"
	"ansy/oca/internal/vmtransfer"
	"github.com/spf13/cobra"
)

// Linked native sandboxes use a managed worker. Unlinked sandboxes can run a
// foreground relay for MCP discovery. SSH carries the protocol and no credentials.
type mcpRelayOptions struct{ managed bool }

func newMCPRelayCommand() *cobra.Command {
	var options mcpRelayOptions
	command := &cobra.Command{Use: "relay <sandbox>", Short: "Ensure a linked sandbox's relay, or serve MCP in the foreground for an unlinked sandbox", Args: cobra.ExactArgs(1), RunE: options.run}
	return command
}

func (options *mcpRelayOptions) run(cmd *cobra.Command, args []string) error {
	if cmd.Flags().Changed("registry") {
		return fmt.Errorf("relay uses the default registry synchronized to the sandbox; omit --registry")
	}
	if !options.managed {
		if handled, err := managedRelayNotice(cmd, args[0]); handled || err != nil {
			return err
		}
	}
	registry, registryPath, err := mcpRegistry(cmd)
	if err != nil {
		return err
	}
	names, err := mcpRelayNames(registry)
	if err != nil {
		return err
	}
	sshText, err := relaySSHConfig(cmd.Context(), args[0])
	if err != nil {
		return err
	}

	sshConfig, host, cleanup, err := mcpRelaySSHConfig(sshText)
	if err != nil {
		return err
	}
	defer cleanup()
	record, err := sandbox.NewStore(configPathSandboxes()).GetSandbox(args[0])
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	transfers, err := transferBroker(registryPath, args[0], record)
	if err != nil {
		return err
	}

	binding := ""
	if transfers != nil {
		binding = transfers.Binding
	}
	err = relay.Relay(ctx, relay.RelayOptions{
		Registry: registryPath, Target: args[0], Instance: record.OpenShellObjectID,
		SSHConfig: sshConfig, SSHHost: host, Socket: localmcp.SandboxRelaySocket,
		Servers: names, Output: cmd.OutOrStdout(),
		Hooks: vmrelay.Hooks(transfers), Binding: binding,
	})
	if ctx.Err() != nil && cmd.Context().Err() == nil {
		return nil
	}
	return err
}

func mcpRelayNames(registry localmcp.Registry) ([]string, error) {
	if _, err := localmcp.NetworkEndpoints(registry); err != nil {
		return nil, err
	}
	var names []string
	for name, server := range registry.Servers {
		if localmcp.HostExecution(server) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func mcpRelaySSHConfig(value string) (string, string, func(), error) {
	fields := strings.Fields(value)
	if len(fields) < 2 || fields[0] != "Host" || strings.ContainsAny(fields[1], "*?!") {
		return "", "", nil, fmt.Errorf("invalid managed sandbox SSH configuration")
	}
	directory, err := os.MkdirTemp("", "noca-mcp-relay-*")
	if err != nil {
		return "", "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	configPath := filepath.Join(directory, "ssh-config")
	if err := os.WriteFile(configPath, []byte(value), 0o600); err != nil {
		cleanup()
		return "", "", nil, err
	}
	return configPath, fields[1], cleanup, nil
}

func transferBroker(registryPath, target string, record sandbox.Record) (*vmtransfer.Broker, error) {
	if record.LinkedVM == "" {
		return nil, nil
	}
	machine, e := newVMStore().Get(record.LinkedVM)
	if e != nil {
		return nil, e
	}
	binding := relay.Digest([]any{record.OpenShellObjectID, machine.ID, machine.Address, machine.Port, machine.Username})
	transfers := &vmtransfer.Broker{Directory: filepath.Join(filepath.Dir(registryPath), "relay-control", "transfers"), Binding: binding, Instance: record.OpenShellObjectID}
	if e = relay.PrivateDir(transfers.Directory); e != nil {
		return nil, e
	}
	transfers.Validate = func() error {
		current, e := sandbox.NewStore(configPathSandboxes()).GetSandbox(target)
		if e != nil || current.OpenShellObjectID != record.OpenShellObjectID || current.LinkedVM != record.LinkedVM {
			return errors.New("transfer_link_changed")
		}
		machine, e := newVMStore().Get(current.LinkedVM)
		if e != nil || relay.Digest([]any{current.OpenShellObjectID, machine.ID, machine.Address, machine.Port, machine.Username}) != binding {
			return errors.New("transfer_link_changed")
		}
		return nil
	}
	transfers.Connect = func(ctx context.Context) (vmtransfer.Remote, string, error) {
		if e := transfers.Validate(); e != nil {
			return nil, "", e
		}
		machine, e := newVMStore().Get(record.LinkedVM)
		if e != nil {
			return nil, "", errors.New("transfer_link_changed")
		}
		return vmtransfer.Dial(ctx, machine)
	}
	return transfers, nil
}

func relaySSHConfig(ctx context.Context, target string) (string, error) {
	client, err := newHarnessClient(target)
	if err != nil {
		return "", err
	}
	if client.AgentRuntime != sandboxpkg.RuntimeNative {
		return "", fmt.Errorf("host MCP relay requires a native-agent sandbox")
	}
	if client.MCPBroker == nil || client.MCPBroker.VerifyRuntime == nil {
		return "", errors.New("MCP runtime protection verifier is unavailable")
	}
	if err = client.MCPBroker.VerifyRuntime(ctx); err != nil {
		return "", err
	}
	result, err := client.Runtime.Run(ctx, "sandbox", "ssh-config", target)
	if err != nil {
		return "", fmt.Errorf("get managed sandbox SSH configuration: %w", err)
	}
	return result.Stdout, nil
}
