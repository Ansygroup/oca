// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "System health check",
	RunE: func(cmd *cobra.Command, args []string) error {
		return errors.New("noca status: not implemented")
	},
}

func init() {
	rootCmd.AddCommand(statusCmd)
}
