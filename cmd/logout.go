// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

var logoutCmd = &cobra.Command{
	Use:    "logout",
	Short:  "Clear stored credentials",
	Hidden: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return errors.New("noca logout: not implemented")
	},
}

func init() {
	rootCmd.AddCommand(logoutCmd)
}
