// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ansy/oca/internal/localmcp"
	"github.com/spf13/cobra"
)

func runMCPTestCommand(t *testing.T, command *cobra.Command, registry string, args ...string) (string, error) {
	t.Helper()
	command.Flags().String("registry", registry, "test registry")
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetArgs(args)
	err := command.Execute()
	return output.String(), err
}

func TestGenericMCPRegistrationLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "servers.yaml")
	_, err := runMCPTestCommand(t, newMCPAddCommand(), path, "docs", "--url", "https://docs.example/mcp",
		"--summary", "Search documentation", "--header-env", "Authorization=DOCS_AUTH")
	if err != nil {
		t.Fatal(err)
	}
	_, err = runMCPTestCommand(t, newMCPAddCommand(), path, "math", "--command", "python3", "--summary", "Arithmetic",
		"--env-var", "TOKEN=MATH_TOKEN", "--", "server.py", "--mode", "stdio")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := localmcp.LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reg.Servers["math"].Args, []string{"server.py", "--mode", "stdio"}) {
		t.Fatal(reg.Servers["math"].Args)
	}
	if reg.Servers["docs"].HeadersEnv["Authorization"] != "DOCS_AUTH" {
		t.Fatal("missing header reference")
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	out, err := runMCPTestCommand(t, newMCPListCommand(), path)
	if err != nil || !strings.Contains(out, "docs\thttp\tSearch documentation") {
		t.Fatalf("%s: %v", out, err)
	}
	if strings.Contains(out, "DOCS_AUTH") || strings.Contains(out, "MATH_TOKEN") {
		t.Fatal("list exposed auth settings")
	}
	_, err = runMCPTestCommand(t, newMCPAddCommand(), path, "docs", "--url", "https://docs.example/mcp", "--summary", "New")
	if err == nil {
		t.Fatal("duplicate registration must require replace")
	}
	_, err = runMCPTestCommand(t, newMCPRemoveCommand(), path, "docs")
	if err != nil {
		t.Fatal(err)
	}
	reg, err = localmcp.LoadRegistry(path)
	if err != nil || len(reg.Servers) != 1 {
		t.Fatal("remove lost stdio registration")
	}
}

func TestGenericMCPRejectsInvalidConfigWithoutWriting(t *testing.T) {
	for _, args := range [][]string{
		{"invalid!", "--command", "python", "--summary", "Math"},
		{"math", "--url", "https://example.com", "--command", "python", "--summary", "Math"},
		{"math", "--url", "https://user:secret-token@example.com", "--summary", "Math"},
		{"math", "--command", "python", "--summary", " "},
		{"math", "--url", "https://example.com", "--summary", "Math", "--header-env", "X=secret value"},
	} {
		path := filepath.Join(t.TempDir(), "servers.yaml")
		_, err := runMCPTestCommand(t, newMCPAddCommand(), path, args...)
		if err == nil {
			t.Fatalf("accepted %v", args)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatal("error exposed a credential")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("invalid config written")
		}
	}
}

func TestGenericMCPRegistrationHasNoReservedServerNames(t *testing.T) {
	for _, name := range []string{"custom_api", "documents", "issue_tracker", "tool_client"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "servers.yaml")
			_, err := runMCPTestCommand(t, newMCPAddCommand(), path, name,
				"--url", "https://arbitrary.example:9443/custom", "--summary", "Custom capabilities")
			if err != nil {
				t.Fatal(err)
			}
			_, err = runMCPTestCommand(t, newMCPAddCommand(), path, name, "--replace",
				"--command", "custom-mcp-server", "--summary", "Updated capabilities", "--", "--stdio")
			if err != nil {
				t.Fatal(err)
			}
			reg, err := localmcp.LoadRegistry(path)
			if err != nil || reg.Servers[name].Command != "custom-mcp-server" || reg.Servers[name].URL != "" {
				t.Fatalf("registration = %#v, error = %v", reg, err)
			}
		})
	}
}
