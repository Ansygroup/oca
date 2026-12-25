// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agentskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const SkillName = "oca-cli"

// legacySkillName is the pre-rename skill directory. Install and
// Uninstall remove it so an upgraded operator is not left with a stale
// duplicate skill. See docs/oca-migration.md.
const legacySkillName = "noca-cli"

type Agent string

const (
	AgentAll     Agent = "all"
	AgentCodex   Agent = "codex"
	AgentClaude  Agent = "claude"
	AgentGeneric Agent = "agents"
)

type Target struct {
	Agent Agent
	Path  string
}

type Result struct {
	Target Target
	Action string
}

func ParseAgent(value string) (Agent, error) {
	switch Agent(strings.ToLower(strings.TrimSpace(value))) {
	case "", AgentAll:
		return AgentAll, nil
	case AgentCodex:
		return AgentCodex, nil
	case AgentClaude:
		return AgentClaude, nil
	case AgentGeneric:
		return AgentGeneric, nil
	default:
		return "", fmt.Errorf("unknown agent %q; expected all, codex, claude, or agents", value)
	}
}

func Targets(home string, agent Agent) ([]Target, error) {
	home = strings.TrimSpace(home)
	if home == "" {
		return nil, errors.New("home directory is required")
	}
	all := []Target{
		{Agent: AgentCodex, Path: filepath.Join(home, ".codex", "skills", SkillName)},
		{Agent: AgentClaude, Path: filepath.Join(home, ".claude", "skills", SkillName)},
		{Agent: AgentGeneric, Path: filepath.Join(home, ".agents", "skills", SkillName)},
	}
	if agent == AgentAll {
		return all, nil
	}
	for _, target := range all {
		if target.Agent == agent {
			return []Target{target}, nil
		}
	}
	return nil, fmt.Errorf("unknown agent %q", agent)
}

func Install(source fs.FS, sourceRoot, home string, agent Agent, dryRun bool) ([]Result, error) {
	files, err := collectFiles(source, sourceRoot)
	if err != nil {
		return nil, err
	}
	targets, err := Targets(home, agent)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(targets))
	for _, target := range targets {
		if dryRun {
			results = append(results, Result{Target: target, Action: "would install"})
			continue
		}
		if err := installTarget(files, target); err != nil {
			return results, err
		}
		_ = os.RemoveAll(filepath.Join(filepath.Dir(target.Path), legacySkillName))
		results = append(results, Result{Target: target, Action: "installed"})
	}
	return results, nil
}

func installTarget(files []sourceFile, target Target) error {
	parent := filepath.Dir(target.Path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create parent directory for %s skill at %s: %w", target.Agent, parent, err)
	}
	tempPath, err := os.MkdirTemp(parent, "."+filepath.Base(target.Path)+".tmp-")
	if err != nil {
		return fmt.Errorf("create temporary directory for %s skill near %s: %w", target.Agent, target.Path, err)
	}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.RemoveAll(tempPath)
		}
	}()
	if err := writeTargetFiles(tempPath, files); err != nil {
		return err
	}
	if err := replaceTarget(tempPath, target); err != nil {
		return err
	}
	cleanupTemp = false
	return nil
}

func writeTargetFiles(tempPath string, files []sourceFile) error {
	for _, file := range files {
		destination := filepath.Join(tempPath, filepath.FromSlash(file.Name))
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return fmt.Errorf("create directory for %s: %w", destination, err)
		}
		if err := os.WriteFile(destination, file.Data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", destination, err)
		}
	}
	return nil
}

func replaceTarget(tempPath string, target Target) error {
	if err := os.Rename(tempPath, target.Path); err == nil {
		return nil
	}
	if removeErr := os.RemoveAll(target.Path); removeErr != nil {
		return fmt.Errorf("replace %s skill at %s with %s: remove existing target: %w", target.Agent, target.Path, tempPath, removeErr)
	}
	if retryErr := os.Rename(tempPath, target.Path); retryErr != nil {
		return fmt.Errorf("replace %s skill at %s with %s: %w", target.Agent, target.Path, tempPath, retryErr)
	}
	return nil
}

func Uninstall(home string, agent Agent, dryRun bool) ([]Result, error) {
	targets, err := Targets(home, agent)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(targets))
	for _, target := range targets {
		if dryRun {
			results = append(results, Result{Target: target, Action: "would uninstall"})
			continue
		}
		if err := os.RemoveAll(target.Path); err != nil {
			return results, fmt.Errorf("remove %s skill at %s: %w", target.Agent, target.Path, err)
		}
		_ = os.RemoveAll(filepath.Join(filepath.Dir(target.Path), legacySkillName))
		results = append(results, Result{Target: target, Action: "uninstalled"})
	}
	return results, nil
}

type sourceFile struct {
	Name string
	Data []byte
}

func collectFiles(source fs.FS, root string) ([]sourceFile, error) {
	root = strings.Trim(strings.TrimSpace(root), "/")
	if root == "" {
		return nil, errors.New("source root is required")
	}
	var files []sourceFile
	err := fs.WalkDir(source, root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, root+"/")
		files = append(files, sourceFile{Name: name, Data: data})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read embedded skill %s: %w", root, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("embedded skill %s has no files", root)
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Name < files[j].Name
	})
	return files, nil
}
