// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"ansy/oca/internal/config"
	"ansy/oca/internal/relay"
	"ansy/oca/internal/sandbox"
	"ansy/oca/internal/sandboxpkg"
	"ansy/oca/internal/vmtransfer"
)

func init() {
	upload := &cobra.Command{Use: "upload <target> <local-path> [destination]", Short: "Upload a file or directory through OpenShell", Long: "Upload a file or directory through OpenShell. For directory uploads, destination is the parent directory: the source directory name is appended. Uploads are rejected if the destination already exists; directory contents are not merged.", Args: cobra.RangeArgs(2, 3), RunE: func(cmd *cobra.Command, args []string) error {
		dest := ""
		if len(args) == 3 {
			dest = args[2]
		}
		return runSandboxUpload(cmd.Context(), cmd.OutOrStdout(), args[0], args[1], dest, false, mustGetBool(cmd, "no-git-ignore"))
	}}
	upload.Flags().Bool("no-git-ignore", false, "Include files excluded by .gitignore")
	skill := &cobra.Command{Use: "skill", Short: "Manage skills in a sandbox"}
	skill.AddCommand(&cobra.Command{Use: "upload <target> <skill-directory>", Short: "Upload a skill and its resources to the agent's skill directory", Long: "Upload a directory containing SKILL.md and optional resources. Uploads are rejected if the destination already exists; directory contents are not merged. Start a new agent task to load changes.", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return runSandboxUpload(cmd.Context(), cmd.OutOrStdout(), args[0], args[1], "", true, true)
	}})
	sandboxCmd.AddCommand(upload, skill)
}

const nativeSkillsProbe = `from pathlib import Path
import os
import importlib.util
if importlib.util.find_spec("noca_agent.skill_library") is not None:
    from noca_agent import skill_library
    # Match the loader's configured directory, including NOCA_SKILLS_DIR.
    # Older images expose only the bundled SKILLS_DIR constant.
    directory = skill_library.skills_directory() if hasattr(skill_library, "skills_directory") else skill_library.SKILLS_DIR
    p = Path(directory).resolve()
else:
    spec = importlib.util.find_spec("noca_agent")
    p = (Path(spec.origin).parent / "skills").resolve()
if not p.is_dir() or not os.access(p, os.W_OK):
    raise SystemExit("Agent skills directory is not writable; recreate the sandbox with the updated CLI")
print(p)`

func runSandboxUpload(ctx context.Context, out io.Writer, target, source, destination string, skill, noGitIgnore bool) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	info, err := uploadSourceInfo(source)
	if err != nil {
		return fmt.Errorf("upload source: %w", err)
	}

	record, err := sandbox.NewStore(config.SandboxesPath()).GetSandbox(target)
	if err != nil {
		return err
	}
	if record.Mode != "managed" {
		return fmt.Errorf("uploads require a managed OpenShell sandbox")
	}
	if err := validateUploadTarget(record, source, skill); err != nil {
		return err
	}
	runtime, err := resolveRuntimeForSandboxRecord(record, io.Discard)
	if err != nil {
		return err
	}
	if skill {
		destination, err = prepareUploadSkills(ctx, runtime, record)
		if err != nil {
			return err
		}
	}
	if err := checkUploadDestination(ctx, runtime, record.ID, source, destination, info.IsDir()); err != nil {
		return err
	}
	args := sandboxUploadArgs(record.ID, source, destination, noGitIgnore)
	if _, err := runtime.Run(ctx, args...); err != nil {
		return fmt.Errorf("upload to sandbox %s: %w", record.ID, err)
	}
	if !skill {
		if err := registerTransferInput(record, destination, source, info.IsDir()); err != nil {
			return err
		}
	}

	destination = uploadReportDestination(info.IsDir(), destination, source)
	return reportSandboxUpload(out, record.ID, source, destination, skill)
}

func sandboxUploadArgs(target, source, destination string, noGitIgnore bool) []string {
	args := []string{"sandbox", "upload"}
	if noGitIgnore {
		args = append(args, "--no-git-ignore")
	}
	args = append(args, target, source)
	if destination != "" {
		args = append(args, destination)
	}
	return args
}

func reportSandboxUpload(out io.Writer, target, source, destination string, skill bool) error {
	result := struct {
		Sandbox     string `json:"sandbox"`
		Source      string `json:"source"`
		Destination string `json:"destination,omitempty"`
		Skill       bool   `json:"skill"`
	}{target, source, destination, skill}
	if wantJSON() {
		return writeJSON(out, result)
	}
	if destination == "" {
		destination = "sandbox working directory"
	}
	_, err := fmt.Fprintf(out, "uploaded %s to %s:%s\n", source, target, destination)
	return err
}

var uploadSkillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func validateUploadSkill(source string, native bool) error {
	// Skill bundles must be self-contained: OpenShell preserves links, whose
	// host targets usually do not exist in the sandbox.
	if err := filepath.WalkDir(source, validateSkillEntry); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(source, "SKILL.md"))
	if err != nil {
		return fmt.Errorf("skill requires SKILL.md: %w", err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return fmt.Errorf("SKILL.md requires YAML frontmatter")
	}
	front, rest, ok := strings.Cut(text[4:], "\n---")
	if !ok || (rest != "" && !strings.HasPrefix(rest, "\n")) {
		return fmt.Errorf("SKILL.md requires closing YAML frontmatter delimiter")
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		Kind        string `yaml:"kind"`
		Profiles    any    `yaml:"profiles"`
	}
	if err := yaml.Unmarshal([]byte(front), &meta); err != nil {
		return fmt.Errorf("invalid skill metadata: %w", err)
	}
	if !uploadSkillName.MatchString(meta.Name) || len(meta.Name) > 64 || meta.Name != filepath.Base(source) {
		return fmt.Errorf("skill name must match its directory, be at most 64 characters, and use lowercase letters, digits and single hyphens")
	}
	if strings.TrimSpace(meta.Description) == "" || utf8.RuneCountInString(meta.Description) > 1024 {
		return fmt.Errorf("skill description is required and must be at most 1024 characters")
	}
	if native {
		return validateNativeSkillMetadata(front)
	}
	return nil
}

func validateNativeSkillMetadata(front string) error {
	var fields map[string]any
	if err := yaml.Unmarshal([]byte(front), &fields); err != nil {
		return err
	}
	if kind, exists := fields["kind"]; exists && kind != "planning" && kind != "execution" {
		return fmt.Errorf("native skill kind must be planning or execution")
	}
	if profiles, exists := fields["profiles"]; exists {
		return validateNativeSkillProfiles(profiles)
	}
	return nil
}

func validateNativeSkillProfiles(value any) error {
	var profiles []any
	switch v := value.(type) {
	case string:
		profiles = []any{v}
	case []any:
		profiles = v
	default:
		return fmt.Errorf("native skill profiles must be a string or list")
	}
	if len(profiles) == 0 {
		return fmt.Errorf("native skill profiles must not be empty")
	}
	for _, p := range profiles {
		if p != "computer_use" && p != "browser_use" && p != "terminal_use" {
			return fmt.Errorf("invalid native skill profile %v", p)
		}
	}
	return nil
}

func validateUploadTarget(record sandbox.Record, source string, skill bool) error {
	if !skill {
		return nil
	}
	if record.Lite || (record.AgentRuntime != sandboxpkg.RuntimeNative && record.AgentRuntime != sandboxpkg.RuntimeCodex) {
		return fmt.Errorf("skill uploads require a native or Codex sandbox")
	}
	if record.AgentRuntime == sandboxpkg.RuntimeCodex && filepath.Base(source) == "noca-runtime" {
		return fmt.Errorf("skill name noca-runtime is reserved for the built-in Codex skill; choose a different name")
	}
	return validateUploadSkill(source, record.AgentRuntime == sandboxpkg.RuntimeNative)
}

func prepareUploadSkills(ctx context.Context, runtime gatewayCommandRunner, record sandbox.Record) (string, error) {
	// The managed Codex package provisions this CODEX_HOME as sandbox-owned.
	// /app itself is root-owned; uploads must not try to create /app/.agents.
	destination := "/app/.codex-home/skills"
	if record.AgentRuntime == sandboxpkg.RuntimeNative {
		// The writable workspace must not shadow the installed skill loader.
		result, err := runtime.Run(ctx, "sandbox", "exec", "-n", record.ID, "--no-tty", "--timeout", "20", "--", "python3", "-I", "-B", "-c", nativeSkillsProbe)
		if err != nil {
			return "", fmt.Errorf("discover native skills directory (recreate older sandboxes with the updated CLI): %w", err)
		}
		destination = strings.TrimSpace(result.Stdout)
		if !path.IsAbs(destination) || strings.ContainsAny(destination, "\n\r\x00") {
			return "", fmt.Errorf("invalid native skills directory %q", destination)
		}
	}
	if _, err := runtime.Run(ctx, "sandbox", "exec", "-n", record.ID, "--no-tty", "--timeout", "20", "--", "mkdir", "-p", destination); err != nil {
		return "", fmt.Errorf("prepare skills directory: %w", err)
	}
	return destination, nil
}

func validateSkillEntry(p string, d os.DirEntry, err error) error {
	if err != nil {
		return err
	}
	if d.Type()&os.ModeSymlink != 0 {
		return fmt.Errorf("skill contains symlink %s; upload a self-contained directory", p)
	}
	if !d.IsDir() && !d.Type().IsRegular() {
		return fmt.Errorf("skill contains non-regular file %s", p)
	}
	return nil
}

// Match OpenShell upload placement, including its top-level directory heuristic.
// Reject the entire directory bundle rather than partially merging its contents.
const uploadDestinationProbe = `import os
import sys
name, destination, directory = sys.argv[1:]
p = destination or "."
if directory == "true" or not destination or destination.endswith("/") or os.path.dirname(destination) == "/":
    p = os.path.join(p, name)
try:
    os.lstat(p)
except FileNotFoundError:
    pass
else:
    raise SystemExit("Upload destination already exists: " + p + "; choose a different destination or skill name")`

func checkUploadDestination(ctx context.Context, runtime gatewayCommandRunner, target, source, destination string, directory bool) error {
	result, err := runtime.Run(ctx, "sandbox", "exec", "-n", target, "--no-tty", "--timeout", "20", "--", "python3", "-I", "-B", "-c", uploadDestinationProbe, filepath.Base(source), destination, fmt.Sprint(directory))
	if err != nil {
		if message := strings.TrimSpace(result.Stderr); strings.HasPrefix(message, "Upload destination already exists:") {
			return fmt.Errorf("%s (no files transferred)", message)
		}
		return fmt.Errorf("check upload destination (no files transferred): %w", err)
	}
	return nil
}

func registerTransferInput(record sandbox.Record, destination, source string, isDir bool) error {
	if record.AgentRuntime != sandboxpkg.RuntimeNative || record.OpenShellObjectID == "" || !strings.HasPrefix(destination, "/") {
		return nil
	}

	directory := filepath.Join(filepath.Dir(config.MCPServersRegistryPath()), "relay-control", "transfers")
	if err := relay.PrivateDir(directory); err != nil {
		return err
	}
	if err := vmtransfer.RecordInput(directory, record.OpenShellObjectID, destination, source, isDir); err != nil {
		return fmt.Errorf("upload completed but transfer input registration failed: %w", err)
	}
	return nil
}

func uploadReportDestination(directory bool, destination, source string) string {
	if directory && destination != "" {
		return path.Join(destination, filepath.Base(source))
	}
	return destination
}

func uploadSourceInfo(source string) (os.FileInfo, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("upload source must be a regular file or directory")
	}
	return info, nil
}
