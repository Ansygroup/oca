// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"testing"
)

func TestTUICommandRegistered(t *testing.T) {
	for _, c := range rootCmd.Commands() {
		if c.Name() == "tui" {
			return
		}
	}
	t.Fatal("root command missing subcommand \"tui\"")
}

func TestPersistentCLIArgs(t *testing.T) {
	orig := cfgFile
	t.Cleanup(func() { cfgFile = orig })

	cfgFile = ""
	if got := persistentCLIArgs(); got != nil {
		t.Fatalf("persistentCLIArgs() = %#v, want nil", got)
	}

	cfgFile = "/tmp/noca.yaml"
	if got := persistentCLIArgs(); len(got) != 2 || got[0] != "--config" || got[1] != "/tmp/noca.yaml" {
		t.Fatalf("persistentCLIArgs() = %#v, want [--config /tmp/noca.yaml]", got)
	}
}
