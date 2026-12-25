// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"ansy/oca/internal/config"
	"ansy/oca/internal/vmtransfer"
	"github.com/spf13/cobra"
	"path/filepath"
)

func newTransferCommand() *cobra.Command {
	root := &cobra.Command{Use: "transfer", Short: "Inspect host-managed file and folder transfers"}
	for _, action := range []string{"list", "status"} {
		action := action
		c := &cobra.Command{Use: action + " <sandbox>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error { return inspectTransfer(cmd, args[0], action) }}
		c.Flags().String("task-id", "", "Filter by task ID")
		if action == "status" {
			c.Flags().String("transfer-id", "", "Transfer ID")
		}
		root.AddCommand(c)
	}
	return root
}

func init() { rootCmd.AddCommand(newTransferCommand()) }

func inspectTransfer(cmd *cobra.Command, target, action string) error {
	task, _ := cmd.Flags().GetString("task-id")
	id, _ := cmd.Flags().GetString("transfer-id")
	b := vmtransfer.Broker{Directory: filepath.Join(filepath.Dir(config.MCPServersRegistryPath()), "relay-control", "transfers")}
	records, e := b.List(target, task)
	if e != nil {
		return e
	}
	if action == "status" {
		if id == "" {
			return fmt.Errorf("--transfer-id is required")
		}
		for _, r := range records {
			if r.ID == id {
				return writeJSON(cmd.OutOrStdout(), r)
			}
		}
		return fmt.Errorf("transfer not found for this sandbox")
	}
	return writeJSON(cmd.OutOrStdout(), records)
}
