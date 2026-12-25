// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

var loginCmd = &cobra.Command{
	Use:    "login",
	Short:  "Authenticate with the platform",
	Hidden: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return errors.New("noca login: not implemented")
	},
}

func init() {
	rootCmd.AddCommand(loginCmd)
}
