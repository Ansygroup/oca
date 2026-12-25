// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"ansy/oca/internal/buildinfo"
	"ansy/oca/internal/config"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/router"
	"ansy/oca/internal/sandbox"
)

// statusReport is the local, read-only health snapshot printed by
// `oca status`. It is collected without any network access and without
// executing OpenShell: missing configuration is reported as
// not-configured (the fail-closed state), never as a command failure,
// and no secret value (provider key, supervisor image reference,
// OpenShell binary path) is ever included — presence and validity only.
type statusReport struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Built   string `json:"built"`

	Config struct {
		Dir               string `json:"dir"`
		DirExists         bool   `json:"dir_exists"`
		LegacyFallback    bool   `json:"legacy_fallback"`
		ConfigFile        string `json:"config_file"`
		ConfigFilePresent bool   `json:"config_file_present"`
		RouterPresent     bool   `json:"router_present"`
		SandboxesPresent  bool   `json:"sandboxes_present"`
	} `json:"config"`

	OpenShell struct {
		RequiredVersion      string `json:"required_version"`
		BinaryEnvSet         bool   `json:"binary_env_set"`
		BinaryAbsolutePath   bool   `json:"binary_absolute_path"`
		BinaryExecutableFile bool   `json:"binary_executable_file"`
		BinaryVersionProbed  bool   `json:"binary_version_probed"`
		SupervisorImageSet   bool   `json:"supervisor_image_set"`
		SupervisorImageValid bool   `json:"supervisor_image_valid"`
	} `json:"openshell"`

	Providers []statusProvider `json:"providers"`

	Sandboxes struct {
		Source      string             `json:"source"`
		Count       int                `json:"count"`
		States      map[string]int     `json:"states"`
		ActiveTasks []statusActiveTask `json:"active_tasks"`
	} `json:"sandboxes"`

	Errors []string `json:"errors,omitempty"`
}

type statusProvider struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	KeySource  string `json:"key_source"` // "env", "ref", or "none"
	KeyEnv     string `json:"key_env,omitempty"`
	KeyPresent bool   `json:"key_present"`
}

type statusActiveTask struct {
	SandboxID string `json:"sandbox_id"`
	TaskID    string `json:"task_id"`
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "System health check",
	Long: "Print a local health snapshot: version, config directory, " +
		"OpenShell fail-closed configuration, router providers, and the " +
		"local sandbox registry. No network access, OpenShell is not " +
		"executed, and no secret values are printed. Use --output json " +
		"for machine-readable output.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		report := collectStatus()
		if wantJSON() {
			return writeJSON(cmd.OutOrStdout(), report)
		}
		return writeStatusText(cmd.OutOrStdout(), report)
	},
}

func init() {
	rootCmd.AddCommand(statusCmd)
}

func collectStatus() statusReport {
	var report statusReport
	report.Version = buildinfo.Version
	report.Commit = buildinfo.Commit
	report.Built = buildinfo.Date
	report.Providers = []statusProvider{}
	report.Sandboxes.Source = "local registry (sandboxes.yaml); OpenShell not contacted"
	report.Sandboxes.States = map[string]int{}
	report.Sandboxes.ActiveTasks = []statusActiveTask{}

	// Config directory (~/.oca, legacy ~/.noca fallback).
	dir := config.Dir()
	report.Config.Dir = dir
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		report.Config.DirExists = true
	}
	if os.Getenv("OCA_CREDENTIAL_ROOT") == "" && os.Getenv("NOCA_CREDENTIAL_ROOT") == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			report.Config.LegacyFallback = dir == filepath.Join(home, config.LegacyDirName)
		}
	}
	configFile := cfgFile
	if configFile == "" {
		configFile = filepath.Join(dir, "config.yaml")
	}
	report.Config.ConfigFile = configFile
	report.Config.ConfigFilePresent = filePresent(configFile)
	report.Config.RouterPresent = filePresent(config.RouterConfigPath())
	report.Config.SandboxesPresent = filePresent(config.SandboxesPath())

	// OpenShell fail-closed configuration: presence/validity only, the
	// binary is never executed and its path is never printed.
	report.OpenShell.RequiredVersion = openshell.Version
	report.OpenShell.BinaryVersionProbed = false
	if binary := firstEnvValue("OCA_OPENSHELL_BIN", "NEMOCLAW_OPENSHELL_BIN"); binary != "" {
		report.OpenShell.BinaryEnvSet = true
		report.OpenShell.BinaryAbsolutePath = filepath.IsAbs(binary)
		if report.OpenShell.BinaryAbsolutePath {
			if info, err := os.Stat(binary); err == nil && info.Mode().IsRegular() &&
				(info.Mode().Perm()&0o111 != 0 || runtime.GOOS == "windows") {
				report.OpenShell.BinaryExecutableFile = true
			}
		}
	}
	if image := strings.TrimSpace(os.Getenv("OCA_OPENSHELL_SUPERVISOR_IMAGE")); image != "" {
		report.OpenShell.SupervisorImageSet = true
		// ValidateSupervisorImage's error embeds the image reference,
		// so only the boolean outcome is reported.
		report.OpenShell.SupervisorImageValid = openshell.ValidateSupervisorImage(image) == nil
	}

	// Router providers: configured types and key presence only. A key
	// referenced by env var is checked for presence, never read into
	// the report; a credential ref is not resolved at all.
	if routerCfg, err := router.LoadConfig(config.RouterConfigPath()); err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("router config: %v", err))
	} else {
		names := make([]string, 0, len(routerCfg.Providers))
		for name := range routerCfg.Providers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			p := routerCfg.Providers[name]
			provider := statusProvider{Name: name, Type: p.Type, KeySource: "none"}
			switch {
			case p.APIKeyEnv != "":
				provider.KeySource = "env"
				provider.KeyEnv = p.APIKeyEnv
				provider.KeyPresent = strings.TrimSpace(os.Getenv(p.APIKeyEnv)) != ""
			case p.APIKeyRef != "":
				provider.KeySource = "ref"
			}
			report.Providers = append(report.Providers, provider)
		}
	}

	// Local sandbox registry: the honest local task signal. Live
	// sandbox state would require contacting OpenShell.
	records, err := sandbox.NewStore(config.SandboxesPath()).LoadRegistry()
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("sandbox registry: %v", err))
	} else {
		report.Sandboxes.Count = len(records)
		for _, record := range records {
			state := strings.TrimSpace(record.State)
			if state == "" {
				state = "unknown"
			}
			report.Sandboxes.States[state]++
			if taskID := strings.TrimSpace(record.ActiveTaskID); taskID != "" {
				report.Sandboxes.ActiveTasks = append(report.Sandboxes.ActiveTasks, statusActiveTask{
					SandboxID: record.ID,
					TaskID:    taskID,
				})
			}
		}
		sort.Slice(report.Sandboxes.ActiveTasks, func(i, j int) bool {
			return report.Sandboxes.ActiveTasks[i].SandboxID < report.Sandboxes.ActiveTasks[j].SandboxID
		})
	}

	return report
}

func filePresent(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func firstEnvValue(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func presentWord(present bool) string {
	if present {
		return "present"
	}
	return "missing"
}

func writeStatusText(w io.Writer, report statusReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "OCA status\n")
	fmt.Fprintf(&b, "Version: %s (commit: %s, built: %s)\n", report.Version, report.Commit, report.Built)

	dirState := "missing"
	if report.Config.DirExists {
		dirState = "exists"
	}
	if report.Config.LegacyFallback {
		dirState += ", legacy ~/.noca fallback"
	}
	fmt.Fprintf(&b, "Config dir: %s (%s)\n", report.Config.Dir, dirState)
	fmt.Fprintf(&b, "Config file: %s (%s)\n", report.Config.ConfigFile, presentWord(report.Config.ConfigFilePresent))
	fmt.Fprintf(&b, "Router config: %s\n", presentWord(report.Config.RouterPresent))

	fmt.Fprintf(&b, "OpenShell: required %s (binary not executed by status)\n", report.OpenShell.RequiredVersion)
	switch {
	case !report.OpenShell.BinaryEnvSet:
		fmt.Fprintf(&b, "  OCA_OPENSHELL_BIN: not set (fail-closed: install OpenShell %s yourself and set it to its absolute path)\n", report.OpenShell.RequiredVersion)
	case report.OpenShell.BinaryAbsolutePath && report.OpenShell.BinaryExecutableFile:
		fmt.Fprintf(&b, "  OCA_OPENSHELL_BIN: set, absolute executable file (version not probed)\n")
	default:
		fmt.Fprintf(&b, "  OCA_OPENSHELL_BIN: set but not usable (must be an absolute path to an executable file reporting exactly %s)\n", report.OpenShell.RequiredVersion)
	}
	switch {
	case !report.OpenShell.SupervisorImageSet:
		fmt.Fprintf(&b, "  OCA_OPENSHELL_SUPERVISOR_IMAGE: not set (fail-closed: no supervisor image is pulled for you)\n")
	case report.OpenShell.SupervisorImageValid:
		fmt.Fprintf(&b, "  OCA_OPENSHELL_SUPERVISOR_IMAGE: set, digest-pinned outside ghcr.io/nvidia\n")
	default:
		fmt.Fprintf(&b, "  OCA_OPENSHELL_SUPERVISOR_IMAGE: set but invalid (must be digest-pinned as name@sha256:<64 hex digest> outside ghcr.io/nvidia)\n")
	}

	if len(report.Providers) == 0 {
		fmt.Fprintf(&b, "Providers: none configured\n")
	} else {
		fmt.Fprintf(&b, "Providers:\n")
		for _, p := range report.Providers {
			key := "no key configured"
			switch p.KeySource {
			case "env":
				if p.KeyPresent {
					key = fmt.Sprintf("key present via $%s", p.KeyEnv)
				} else {
					key = fmt.Sprintf("key missing: $%s is not set", p.KeyEnv)
				}
			case "ref":
				key = "key via credential ref (not resolved by status)"
			}
			fmt.Fprintf(&b, "  %s (%s): %s\n", p.Name, p.Type, key)
		}
	}

	fmt.Fprintf(&b, "Sandboxes: %d in local registry (OpenShell not contacted)\n", report.Sandboxes.Count)
	if len(report.Sandboxes.States) > 0 {
		states := make([]string, 0, len(report.Sandboxes.States))
		for state := range report.Sandboxes.States {
			states = append(states, state)
		}
		sort.Strings(states)
		parts := make([]string, 0, len(states))
		for _, state := range states {
			parts = append(parts, fmt.Sprintf("%s=%d", state, report.Sandboxes.States[state]))
		}
		fmt.Fprintf(&b, "  states: %s\n", strings.Join(parts, ", "))
	}
	if len(report.Sandboxes.ActiveTasks) == 0 {
		fmt.Fprintf(&b, "  active tasks: none recorded\n")
	} else {
		for _, task := range report.Sandboxes.ActiveTasks {
			fmt.Fprintf(&b, "  active task: sandbox %s, task %s\n", task.SandboxID, task.TaskID)
		}
	}

	for _, errText := range report.Errors {
		fmt.Fprintf(&b, "Error: %s\n", errText)
	}

	_, err := io.WriteString(w, b.String())
	return err
}
