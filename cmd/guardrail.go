// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"ansy/oca/internal/config"
	"ansy/oca/internal/guardrail"
	"ansy/oca/internal/router"
)

const (
	guardrailAPIKeyEnvFlag = "api-key-env"
	guardrailConfigFile    = "config.yaml"
)

func guardrailManager() guardrail.Manager {
	return guardrail.Manager{Root: filepath.Join(config.Dir(), "guardrails")}
}

func newGuardrailCommand() *cobra.Command {
	group := &cobra.Command{Use: "guardrail", Short: "Manage the local NeMo Guardrails input-check service"}
	setup := &cobra.Command{Use: "setup", Short: "Build the Python 3.12 Guardrails image and install its policy", RunE: runGuardrailSetup}
	setup.Flags().String("python", "", "Deprecated; only python3.12 is accepted (Python runs inside Docker)")
	configure := &cobra.Command{Use: "configure", Short: "Configure the Guardrails model endpoint and API key", RunE: runGuardrailConfigure}
	configure.Flags().String("model", "", "Safety model ID")
	configure.Flags().String("endpoint", "", "Direct OpenAI-compatible API base URL, including /v1")
	configure.Flags().String(guardrailAPIKeyEnvFlag, "", "Environment variable holding the API key")
	configure.Flags().Bool("api-key-stdin", false, "Read and save the API key from stdin in a 0600 file")
	configure.Flags().Int("port", 0, "Guardrails server port (default 8000)")
	configure.Flags().Int("timeout-seconds", 0, "Router input-check timeout in seconds")
	start := &cobra.Command{Use: "start", Short: "Start Guardrails and enable router input checks", RunE: runGuardrailStart}
	enable := &cobra.Command{Use: "enable", Short: "Enable router input checks after verifying Guardrails", RunE: runGuardrailEnable}
	disable := &cobra.Command{Use: "disable", Short: "Disable router input checks", RunE: runGuardrailDisable}
	status := &cobra.Command{Use: "status", Short: "Show Guardrails service and router policy status", RunE: runGuardrailStatus}
	stop := &cobra.Command{Use: "stop", Short: "Stop managed Guardrails (router remains fail-closed)", RunE: runGuardrailStop}
	group.AddCommand(setup, configure, start, enable, disable, status, stop)
	return group
}

func runGuardrailSetup(cmd *cobra.Command, _ []string) error {
	python, _ := cmd.Flags().GetString("python")
	if err := guardrailManager().Setup(cmd.Context(), python, cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
		return err
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), "Python 3.12 Guardrails image built. Run noca guardrail configure, then noca guardrail start.")
	return err
}

func runGuardrailConfigure(cmd *cobra.Command, _ []string) error {
	mgr := guardrailManager()
	running, err := mgr.HasActiveServer(cmd.Context())
	if err != nil {
		return err
	}
	if running {
		return errors.New("stop Guardrails before changing its configuration")
	}
	cfg, err := guardrail.Load(filepath.Join(mgr.Root, guardrailConfigFile))
	if err != nil {
		return fmt.Errorf("load Guardrails config; run setup first: %w", err)
	}
	if !guardrailConfigureChanged(cmd) {
		return errors.New("specify at least one configuration flag")
	}
	if cmd.Flags().Changed(guardrailAPIKeyEnvFlag) && cmd.Flags().Changed("api-key-stdin") {
		return errors.New("choose either --api-key-env or --api-key-stdin")
	}
	applyGuardrailFlags(cmd, &cfg)
	if err := cfg.Validate(); err != nil {
		return err
	}
	keyStdin, _ := cmd.Flags().GetBool("api-key-stdin")
	if keyStdin {
		ref, err := mgr.SaveKey(cmd.Context(), cmd.InOrStdin())
		if err != nil {
			return err
		}
		cfg.CredentialSource, cfg.CredentialRef = "file", ref
		if ref != "" {
			cfg.CredentialSource = "store"
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := guardrail.Save(filepath.Join(mgr.Root, guardrailConfigFile), cfg); err != nil {
		return err
	}
	if err := syncRouterGuardrails(cfg, false); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "Guardrails configured. Start it with: noca guardrail start")
	return err
}

func guardrailConfigureChanged(cmd *cobra.Command) bool {
	for _, name := range []string{"model", "endpoint", guardrailAPIKeyEnvFlag, "api-key-stdin", "port", "timeout-seconds"} {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

func applyGuardrailFlags(cmd *cobra.Command, cfg *guardrail.Config) {
	if cmd.Flags().Changed("model") {
		cfg.Model, _ = cmd.Flags().GetString("model")
	}
	if cmd.Flags().Changed("endpoint") {
		cfg.Endpoint, _ = cmd.Flags().GetString("endpoint")
		cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	}
	if cmd.Flags().Changed(guardrailAPIKeyEnvFlag) {
		cfg.APIKeyEnv, _ = cmd.Flags().GetString(guardrailAPIKeyEnvFlag)
		cfg.CredentialSource = "env"
		cfg.CredentialRef = ""
	}
	if cmd.Flags().Changed("port") {
		cfg.Port, _ = cmd.Flags().GetInt("port")
	}
	if cmd.Flags().Changed("timeout-seconds") {
		cfg.TimeoutSeconds, _ = cmd.Flags().GetInt("timeout-seconds")
	}
}

func syncRouterGuardrails(cfg guardrail.Config, enable bool) error {
	path := config.RouterConfigPath()
	routerCfg, err := router.LoadConfig(path)
	if err != nil {
		return fmt.Errorf("load router config: %w", err)
	}
	routerCfg.Guardrails.URL = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	routerCfg.Guardrails.ConfigID = guardrail.ConfigID
	routerCfg.Guardrails.Model = cfg.Model
	routerCfg.Guardrails.TimeoutSeconds = cfg.TimeoutSeconds
	if enable {
		routerCfg.Guardrails.Enabled = true
	}
	if err := routerCfg.Validate(); err != nil {
		return fmt.Errorf("validate router config: %w", err)
	}
	return router.SaveConfig(path, routerCfg)
}

func runGuardrailStart(cmd *cobra.Command, _ []string) error {
	mgr := guardrailManager()
	started, err := mgr.Start(cmd.Context())
	if err != nil {
		return err
	}
	if !started {
		if _, err := mgr.Verify(cmd.Context()); err != nil {
			return err
		}
	}
	cfg, err := guardrail.Load(filepath.Join(mgr.Root, guardrailConfigFile))
	if err != nil {
		return err
	}
	if err := syncRouterGuardrails(cfg, true); err != nil {
		if started {
			_, _ = mgr.Stop(cmd.Context())
		}
		return fmt.Errorf("enable router guardrails: %w", err)
	}
	message := "Guardrails already running; router input checks enabled."
	if started {
		message = "Guardrails started and verified; router input checks enabled."
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), message)
	return err
}

func runGuardrailEnable(cmd *cobra.Command, _ []string) error {
	cfg, err := guardrailManager().Verify(cmd.Context())
	if err != nil {
		return err
	}
	if err := syncRouterGuardrails(cfg, true); err != nil {
		return fmt.Errorf("enable router guardrails: %w", err)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "Router input checks enabled.")
	return err
}

func runGuardrailDisable(cmd *cobra.Command, _ []string) error {
	path := config.RouterConfigPath()
	routerCfg, err := router.LoadConfig(path)
	if err != nil {
		return fmt.Errorf("load router config: %w", err)
	}
	routerCfg.Guardrails.Enabled = false
	if err := router.SaveConfig(path, routerCfg); err != nil {
		return fmt.Errorf("disable router guardrails: %w", err)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "Router input checks disabled. Guardrails service state is unchanged.")
	return err
}

func runGuardrailStatus(cmd *cobra.Command, _ []string) error {
	status, err := guardrailManager().Status(cmd.Context())
	if err != nil {
		return err
	}
	routerCfg, err := router.LoadConfig(config.RouterConfigPath())
	if err != nil {
		return err
	}
	if wantJSON() {
		return writeJSON(cmd.OutOrStdout(), struct {
			guardrail.Status
			RouterEnabled bool `json:"router_enabled"`
		}{status, routerCfg.Guardrails.Enabled})
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Installed: %t\nConfigured: %t\nRunning: %t\nRouter input checks: %t\n", status.Installed, status.Configured, status.Running, routerCfg.Guardrails.Enabled)
	if status.Configured {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Model: %s\nEndpoint: %s\nURL: %s\n", status.Model, status.Endpoint, status.URL)
	}
	if status.Container != "" {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Container: %s\n", status.Container)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Logs: %s\n", status.LogsCommand)
	return err
}

func runGuardrailStop(cmd *cobra.Command, _ []string) error {
	stopped, err := guardrailManager().Stop(cmd.Context())
	if err != nil {
		return err
	}
	if stopped {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "Guardrails stopped. Router input checks remain enabled and fail closed until Guardrails restarts.")
	} else {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "Guardrails is not running. Router input-check configuration is unchanged.")
	}
	return err
}

func init() { rootCmd.AddCommand(newGuardrailCommand()) }
