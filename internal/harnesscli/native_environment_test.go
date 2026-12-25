// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
)

func TestNativeMCPCheckLoadsRuntimeEnvironmentAndPreservesArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sandbox command uses Linux sh")
	}
	directory := t.TempDir()
	environment := filepath.Join(directory, "runtime.env")
	if err := os.WriteFile(environment, []byte("MCP_NATIVE_CHECK_FIXTURE='runtime-only'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// This value is intentionally absent from the launcher process environment.
	t.Setenv("MCP_NATIVE_CHECK_FIXTURE", "")
	program := filepath.Join(directory, "python3")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n[ \"$MCP_NATIVE_CHECK_FIXTURE\" = runtime-only ] || exit 9\n[ \"${9}\" = mcp-check ] || exit 10\n[ \"${11}\" = 'literal $(false) argument' ] || exit 11\nprintf '%s' '{\"ok\":true,\"data\":{\"tool_count\":1}}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	client := &Client{AgentRuntime: sandboxpkg.RuntimeNative, Runtime: nativeTestRunner(func(args []string) (openshell.Result, error) {
		marker := slices.Index(args, "--")
		command := slices.Clone(args[marker+1:])
		command[2] = strings.ReplaceAll(command[2], "/app/runtime.env", shellQuote(environment))
		for i, arg := range command {
			if arg == "python3" {
				command[i] = program
			}
		}
		output, err := exec.CommandContext(context.Background(), command[0], command[1:]...).CombinedOutput()
		return openshell.Result{Stdout: string(output)}, err
	})}
	if _, err := client.CheckMCP(t.Context(), "sandbox", "literal $(false) argument", 30); err != nil {
		t.Fatal(err)
	}
}
