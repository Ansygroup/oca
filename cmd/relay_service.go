// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ansy/oca/internal/relayservice"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/sandboxpkg"
	"github.com/spf13/cobra"
)

func linkedRelayService(record sandbox.Record) (relayservice.Service, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return relayservice.Service{}, err
	}
	executable, err := os.Executable()
	if err != nil {
		return relayservice.Service{}, err
	}
	configuration := cfgFile
	if configuration != "" {
		configuration, err = filepath.Abs(configuration)
		if err != nil {
			return relayservice.Service{}, err
		}
	}
	return relayservice.Service{Home: home, Executable: executable, Config: configuration, Target: record.ID, Instance: record.OpenShellObjectID}, nil
}
func reconcileLinkedRelay(ctx context.Context, record sandbox.Record) error {
	if record.Lite || (record.AgentRuntime != "" && record.AgentRuntime != sandboxpkg.RuntimeNative) {
		return nil
	}
	service, err := linkedRelayService(record)
	if err != nil {
		return err
	}
	if record.LinkedVM == "" {
		if err = service.Remove(ctx); err != nil {
			return err
		}
		return sandbox.NewStore(configPathSandboxes()).SetRelayPID(record, 0)
	}
	return service.Ensure(ctx)
}
func newRelayWorkerCommand() *cobra.Command {
	var instance string
	command := &cobra.Command{Use: "relay-worker <sandbox>", Hidden: true, Args: cobra.ExactArgs(1)}
	command.Flags().StringVar(&instance, "instance", "", "Expected sandbox instance")
	command.RunE = func(cmd *cobra.Command, args []string) error {
		store := sandbox.NewStore(configPathSandboxes())
		record, err := relayWorkerRecord(store, args[0])
		if err != nil {
			return err
		}
		if record.OpenShellObjectID != instance || record.LinkedVM == "" {
			return removeOrphanRelay(cmd.Context(), args[0], instance)
		}
		if err = store.SetRelayPID(record, os.Getpid()); err != nil {
			return err
		}
		record.RelayPID = os.Getpid()
		defer func() { _ = store.SetRelayPID(record, 0) }()
		ctx, cancel := context.WithCancel(cmd.Context())
		defer cancel()
		done := make(chan struct{})
		go watchRelayLink(ctx, cancel, store, record, done)
		cmd.SetContext(ctx)
		options := mcpRelayOptions{managed: true}
		err = options.run(cmd, args)
		cancel()
		<-done
		return err
	}
	return command
}
func removeOrphanRelay(ctx context.Context, target, instance string) error {
	service, err := linkedRelayService(sandbox.Record{ID: target, OpenShellObjectID: instance})
	if err != nil {
		return err
	}
	return service.Remove(ctx)
}
func watchRelayLink(ctx context.Context, cancel context.CancelFunc, store *sandbox.Store, expected sandbox.Record, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			current, err := store.GetSandbox(expected.ID)
			if err != nil || current.OpenShellObjectID != expected.OpenShellObjectID || current.LinkedVM != expected.LinkedVM {
				cancel()
				return
			}
		}
	}
}
func managedRelayNotice(cmd *cobra.Command, target string) (bool, error) {
	record, err := sandbox.NewStore(configPathSandboxes()).GetSandbox(target)
	if err != nil {
		return false, err
	}
	if record.LinkedVM == "" || record.Lite || record.AgentRuntime != sandboxpkg.RuntimeNative {
		return false, nil
	}
	if err = reconcileLinkedRelay(cmd.Context(), record); err != nil {
		return true, err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "The linked sandbox's managed relay is enabled for all configured host MCP servers and VM transfers.")
	return true, err
}
func init() { rootCmd.AddCommand(newRelayWorkerCommand()) }

// Sync restarts only the target's managed relay; foreground relays remain manual.
var restartSyncedRelay = func(ctx context.Context, target string) error {
	record, err := relayWorkerRecord(sandbox.NewStore(configPathSandboxes()), target)
	if err != nil {
		return err
	}
	if record.LinkedVM == "" || record.Lite || (record.AgentRuntime != "" && record.AgentRuntime != sandboxpkg.RuntimeNative) {
		return nil
	}
	service, err := linkedRelayService(record)
	if err != nil {
		return err
	}
	return service.Restart(ctx)
}

// Registry read failures are retryable; only a confirmed missing link removes
// the persistent service definition.
func relayWorkerRecord(store *sandbox.Store, target string) (sandbox.Record, error) {
	records, err := store.LoadRegistry()
	if err != nil {
		return sandbox.Record{}, err
	}
	for _, record := range records {
		if record.ID == target {
			return record, nil
		}
	}
	return sandbox.Record{}, nil
}
