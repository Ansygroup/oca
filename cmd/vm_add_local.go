// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"

	"ansy/oca/internal/vm"
	"github.com/spf13/cobra"
)

func newVMAddLocalCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "local",
		Short: "Register this machine and provision cached/downloaded services without SSH",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := localVMAddOptions(cmd)
			if err != nil {
				return err
			}
			reporter := newVMAddReporter(cmd)
			opts.Progress, opts.Verbose = reporter.Handle, verbose
			ctx, stop := vmServiceContext(cmd)
			defer stop()
			record, err := newVMManager().Add(ctx, opts)
			reporter.Close()
			if err != nil {
				return err
			}
			if wantJSON() {
				return writeJSON(cmd.OutOrStdout(), newVMActionJSON(record))
			}
			if err := renderVMAddSummary(cmd.OutOrStdout(), record); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Manage services with: noca vm services status|start|stop|restart %s\nLink a sandbox with: noca sandbox link <sandbox-name> %s\nThe advertised address is %s; use --host to override automatic address detection.\n", record.DisplayName, record.DisplayName, record.Address)
			return err
		},
	}
	command.Flags().String("name", "local", "Name for this machine in the VM registry")
	command.Flags().String("host", "", "Override the automatically detected service address advertised to sandboxes")
	command.Flags().String(serviceTagFlagName, "", "NOCA service package tag; uses the usual cache/download flow")
	return command
}

func localVMAddOptions(cmd *cobra.Command) (vm.AddOptions, error) {
	name, _ := cmd.Flags().GetString("name")
	host, _ := cmd.Flags().GetString("host")
	name, host = strings.TrimSpace(name), strings.TrimSpace(host)
	if name == "" || (cmd.Flags().Changed("host") && host == "") {
		return vm.AddOptions{}, fmt.Errorf("--name and --host must not be empty")
	}
	return vm.AddOptions{Kind: vm.KindLocal, DisplayName: name, Address: host, NOCAServicesVersion: vmServiceVersionFromFlagOrConfig(cmd)}, nil
}

func init() { vmAddCmd.AddCommand(newVMAddLocalCommand()) }
