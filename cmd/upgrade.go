// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

var upgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Self-update to latest version",
	RunE: func(cmd *cobra.Command, args []string) error {
		return errors.New("noca upgrade: not implemented")
	},
}

func init() {
	rootCmd.AddCommand(upgradeCmd)
}
