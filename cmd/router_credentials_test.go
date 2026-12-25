// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"ansy/oca/internal/router"
)

func providerCredentialCommand(t *testing.T, source *cobra.Command) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	source.Flags().VisitAll(func(flag *pflag.Flag) {
		if err := flag.Value.Set(flag.DefValue); err != nil {
			t.Fatal(err)
		}
		flag.Changed = false
	})
	command := &cobra.Command{Use: source.Use, Args: source.Args, RunE: source.RunE, SilenceUsage: true, SilenceErrors: true}
	command.Flags().AddFlagSet(source.Flags())
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	t.Cleanup(func() {
		source.Flags().VisitAll(func(flag *pflag.Flag) { _ = flag.Value.Set(flag.DefValue); flag.Changed = false })
	})
	return command, &output
}

func TestRouterProviderCredentialsUseStdinAndPersistOnlyReference(t *testing.T) {
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			path := seedRouterConfig(t, nil)
			const key = "distinctive-router-secret-123"
			t.Setenv("NVIDIA_API_KEY", "")
			source, args := routerProviderCreateCmd, []string{"--name", "new-provider", "--type", "nvidia", "--api-key-stdin"}
			name := "new-provider"
			if operation == "update" {
				source, args, name = routerProviderUpdateCmd, []string{"nvidia", "--api-key-stdin"}, "nvidia"
			}
			command, output := providerCredentialCommand(t, source)
			command.SetIn(strings.NewReader(key + "\n"))
			command.SetArgs(args)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			assertProviderCredentialReference(t, path, name, key, output.String())
		})
	}
}

func assertProviderCredentialReference(t *testing.T, path, name, key, output string) {
	t.Helper()
	cfg, err := router.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers[name].APIKeyEnv != "NVIDIA_API_KEY" || os.Getenv("NVIDIA_API_KEY") != key {
		t.Fatal("API key environment/reference did not match")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data)+output, key) {
		t.Fatal("API key disclosed in configuration or command output")
	}
}

func TestRouterProviderRejectsRawAPIKeyWithoutEchoingValue(t *testing.T) {
	const key = "distinctive-argv-secret-123"
	for _, source := range []*cobra.Command{routerProviderCreateCmd, routerProviderUpdateCmd} {
		for _, args := range [][]string{{"--api-key", key}, {"--api-key=" + key}} {
			command, output := providerCredentialCommand(t, source)
			command.SetArgs(args)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), "unknown flag: --api-key") {
				t.Fatalf("expected removed --api-key flag to be rejected: %v", err)
			}
			if strings.Contains(err.Error()+output.String(), key) {
				t.Fatal("rejected API key disclosed in diagnostics")
			}
		}
	}
}

func TestRouterAPIKeyStdinValidationDoesNotDiscloseInput(t *testing.T) {
	const key = "distinctive-stdin-secret"
	for _, input := range []string{
		"", " \n", key + "\nsecond-line", key + "\x00", strings.Repeat(key, maxRouterAPIKeyBytes),
		"\n" + key, key + "\n\n", "\r\n" + key, key + "\r\n\r\n",
		key + "\rsecond-line", key + "\r", key + "\x00\n",
	} {
		t.Run("invalid", func(t *testing.T) {
			t.Setenv("SMOKE_ROUTER_KEY", "original")
			command := &cobra.Command{}
			command.SetIn(strings.NewReader(input))
			err := setRouterAPIKeyFromStdin(command, "SMOKE_ROUTER_KEY")
			if err == nil || strings.Contains(err.Error(), key) || os.Getenv("SMOKE_ROUTER_KEY") != "original" {
				t.Fatalf("invalid input not safely rejected: %v", err)
			}
		})
	}
	command := &cobra.Command{}
	command.SetIn(apiKeyErrorReader{})
	err := setRouterAPIKeyFromStdin(command, "SMOKE_ROUTER_KEY")
	if err == nil || strings.Contains(err.Error(), "sensitive-reader-data") {
		t.Fatalf("reader error not safely handled: %v", err)
	}
}

func TestRouterAPIKeyStdinPreservesKeyAndRemovesOneLineEnding(t *testing.T) {
	for _, tc := range []struct {
		name, input, key string
	}{
		{"no line ending", "stdin-secret", "stdin-secret"},
		{"LF", "stdin-secret\n", "stdin-secret"},
		{"CRLF", "stdin-secret\r\n", "stdin-secret"},
		{"preserve whitespace", " \tstdin-secret\t \n", " \tstdin-secret\t "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SMOKE_ROUTER_KEY", "original")
			command := &cobra.Command{}
			command.SetIn(strings.NewReader(tc.input))
			if err := setRouterAPIKeyFromStdin(command, "SMOKE_ROUTER_KEY"); err != nil {
				t.Fatal(err)
			}
			if os.Getenv("SMOKE_ROUTER_KEY") != tc.key {
				t.Fatal("API key changed beyond removal of one trailing line ending")
			}
		})
	}
}

type apiKeyErrorReader struct{}

func (apiKeyErrorReader) Read([]byte) (int, error) {
	return 0, errors.New("sensitive-reader-data")
}

func TestRouterProviderEnvironmentReferenceDoesNotReadStdin(t *testing.T) {
	cfgPath := seedRouterConfig(t, nil)
	t.Setenv("NVIDIA_API_KEY", "existing-secret")
	command, _ := providerCredentialCommand(t, routerProviderCreateCmd)
	command.SetIn(apiKeyErrorReader{})
	command.SetArgs([]string{"--name", "env-provider", "--type", "nvidia", "--from-existing"})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	cfg, err := router.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Providers["env-provider"].BaseURL; got != "https://integrate.api.nvidia.com" {
		t.Fatalf("persisted NVIDIA default = %q", got)
	}

}
