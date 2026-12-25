// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"

	"github.com/spf13/cobra"
)

func init() {
	var task string
	command := &cobra.Command{
		Use:   "audit <sandbox> --task-id <id>",
		Short: "Inspect host-verified MCP approvals and execution outcomes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newHarnessClient(args[0])
			if err != nil {
				return err
			}
			if client.MCPBroker == nil {
				return errors.New("no host MCP registrations")
			}
			data, err := client.MCPBroker.Run(cmd.Context(), map[string]any{
				"op": "audit", "target": args[0], "task": task,
			})
			if err != nil {
				return err
			}
			payload, err := json.Marshal(data)
			if err != nil {
				return err
			}
			return writeJSONPayload(cmd.OutOrStdout(), payload)
		},
	}
	command.Flags().StringVar(&task, "task-id", "", "Task identifier")
	_ = command.MarkFlagRequired("task-id")
	mcpCmd.AddCommand(command)
}
