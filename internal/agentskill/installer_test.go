// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agentskill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestParseAgent(t *testing.T) {
	tests := map[string]Agent{
		"":       AgentAll,
		"all":    AgentAll,
		"codex":  AgentCodex,
		"claude": AgentClaude,
		"agents": AgentGeneric,
	}
	for input, want := range tests {
		got, err := ParseAgent(input)
		if err != nil {
			t.Fatalf("ParseAgent(%q) error = %v", input, err)
		}
		if got != want {
			t.Fatalf("ParseAgent(%q) = %q, want %q", input, got, want)
		}
	}
	if _, err := ParseAgent("other"); err == nil || !strings.Contains(err.Error(), "expected all, codex, claude, or agents") {
		t.Fatalf("ParseAgent(other) error = %v, want supported agents", err)
	}
}

func TestInstallInstallsSkillForAllAgents(t *testing.T) {
	home := t.TempDir()
	source := fstest.MapFS{
		"noca-cli/SKILL.md":                 {Data: []byte("skill")},
		"noca-cli/agents/openai.yaml":       {Data: []byte("display_name: NOCA CLI\n")},
		"noca-cli/reference/commands.md":    {Data: []byte("commands")},
		"noca-cli/prompts/sandbox-task.md":  {Data: []byte("prompt")},
		"noca-cli/prompts/second-prompt.md": {Data: []byte("prompt two")},
	}

	results, err := Install(source, SkillName, home, AgentAll, false)
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}
	for _, dir := range []string{
		filepath.Join(home, ".codex", "skills", SkillName),
		filepath.Join(home, ".claude", "skills", SkillName),
		filepath.Join(home, ".agents", "skills", SkillName),
	} {
		data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil {
			t.Fatalf("ReadFile(%s/SKILL.md) error = %v", dir, err)
		}
		if string(data) != "skill" {
			t.Fatalf("SKILL.md = %q, want skill", data)
		}
	}
}

func TestInstallReplacesOnlyManagedSkill(t *testing.T) {
	home := t.TempDir()
	managed := filepath.Join(home, ".codex", "skills", SkillName)
	sibling := filepath.Join(home, ".codex", "skills", "other-skill")
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managed, "old.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "keep.md"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	source := fstest.MapFS{"noca-cli/SKILL.md": {Data: []byte("new")}}
	if _, err := Install(source, SkillName, home, AgentCodex, false); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(managed, "old.md")); !os.IsNotExist(err) {
		t.Fatalf("old managed file still exists or stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(sibling, "keep.md")); err != nil {
		t.Fatalf("sibling skill was touched: %v", err)
	}
}

func TestInstallDryRunDoesNotWrite(t *testing.T) {
	home := t.TempDir()
	source := fstest.MapFS{"noca-cli/SKILL.md": {Data: []byte("skill")}}

	results, err := Install(source, SkillName, home, AgentClaude, true)
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if len(results) != 1 || results[0].Action != "would install" {
		t.Fatalf("results = %#v, want dry-run install result", results)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", SkillName)); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote skill or stat error = %v", err)
	}
}

func TestInstallLeavesExistingSkillWhenStagingFails(t *testing.T) {
	home := t.TempDir()
	managed := filepath.Join(home, ".codex", "skills", SkillName)
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managed, "SKILL.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	source := fstest.MapFS{
		"noca-cli/" + strings.Repeat("a", 300): {Data: []byte("new")},
	}
	if _, err := Install(source, SkillName, home, AgentCodex, false); err == nil {
		t.Fatal("Install() error = nil, want staging failure")
	}
	data, err := os.ReadFile(filepath.Join(managed, "SKILL.md"))
	if err != nil {
		t.Fatalf("ReadFile(existing SKILL.md) error = %v", err)
	}
	if string(data) != "old" {
		t.Fatalf("existing SKILL.md = %q, want old", data)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(managed), "."+SkillName+".tmp-*"))
	if err != nil {
		t.Fatalf("Glob(temp dirs) error = %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary install directories were not cleaned up: %v", matches)
	}
}

func TestUninstallRemovesOnlyManagedSkill(t *testing.T) {
	home := t.TempDir()
	managed := filepath.Join(home, ".agents", "skills", SkillName)
	sibling := filepath.Join(home, ".agents", "skills", "other-skill")
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}

	results, err := Uninstall(home, AgentGeneric, false)
	if err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if len(results) != 1 || results[0].Action != "uninstalled" {
		t.Fatalf("results = %#v, want uninstall result", results)
	}
	if _, err := os.Stat(managed); !os.IsNotExist(err) {
		t.Fatalf("managed skill still exists or stat error = %v", err)
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatalf("sibling skill was touched: %v", err)
	}
}
