// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"ansy/oca/internal/vm"
	"testing"
)

func TestVMAddLocalOptions(t *testing.T) {
	command := newVMAddLocalCommand()
	if err := command.ParseFlags([]string{"--name", "my-machine", "--host", "192.0.2.10", "--service-tag", "v0.0.60"}); err != nil {
		t.Fatal(err)
	}
	opts, err := localVMAddOptions(command)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Kind != vm.KindLocal || opts.DisplayName != "my-machine" || opts.Address != "192.0.2.10" || opts.Password != "" || opts.NOCAServicesVersion != "0.0.60" {
		t.Fatalf("options = %#v", opts)
	}
	found, _, err := vmAddCmd.Find([]string{"local"})
	if err != nil || found.Name() != "local" {
		t.Fatal("vm add local is not wired")
	}
	if err := command.ParseFlags([]string{"--password", "ssh-secret"}); err == nil {
		t.Fatal("local accepts SSH password")
	}
	if err := command.Args(command, []string{"extra"}); err == nil {
		t.Fatal("unexpected positional argument accepted")
	}
}

func TestVMAddLocalDefaultsToAddressDetection(t *testing.T) {
	command := newVMAddLocalCommand()
	opts, err := localVMAddOptions(command)
	if err != nil || opts.Address != "" {
		t.Fatalf("expected automatic detection, address=%q error=%v", opts.Address, err)
	}
	if err := command.ParseFlags([]string{"--host", ""}); err != nil {
		t.Fatal(err)
	}
	if _, err := localVMAddOptions(command); err == nil {
		t.Fatal("explicit empty override accepted")
	}
}
