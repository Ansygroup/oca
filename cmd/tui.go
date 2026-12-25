// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"ansy/oca/internal/tui"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Launch the NOCA operator TUI",
	Long:  "Interactive terminal UI for sandboxes, VMs, tasks, inference routing, logs, and settings.",
	RunE: func(cmd *cobra.Command, args []string) error {
		if output != "text" {
			return fmt.Errorf("tui requires text output (got %q); omit -o or use -o text", output)
		}
		binary, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve noca binary: %w", err)
		}
		return tui.Run(cmd.Context(), tui.Options{
			Binary:   binary,
			BaseArgs: persistentCLIArgs(),
		})
	},
}

func init() {
	rootCmd.AddCommand(tuiCmd)
}

// persistentCLIArgs returns flags passed to nested CLI subprocesses invoked by the TUI runtime.
func persistentCLIArgs() []string {
	if cfgFile == "" {
		return nil
	}
	return []string{"--config", cfgFile}
}
