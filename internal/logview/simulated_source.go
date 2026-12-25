// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package logview

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ansy/oca/internal/config"
)

const invalidSandboxTargetError = "invalid sandbox target %q"

// SimulatedSandboxLogSource loads logs from a filesystem-backed simulated sandbox.
type SimulatedSandboxLogSource struct {
	root   string
	target string
}

// NewSimulatedSandboxLogSource creates a source rooted at root for target.
func NewSimulatedSandboxLogSource(root, target string) *SimulatedSandboxLogSource {
	return &SimulatedSandboxLogSource{root: root, target: target}
}

// NewDefaultSimulatedSandboxLogSource loads from ~/.noca/simulated.
func NewDefaultSimulatedSandboxLogSource(target string) *SimulatedSandboxLogSource {
	return NewSimulatedSandboxLogSource(filepath.Join(config.Dir(), "simulated"), target)
}

// Load reads the container transcript and execution runs for the sandbox target.
func (s *SimulatedSandboxLogSource) Load() (Dataset, error) {
	containerPath, err := sandboxFilePath(s.root, s.target, "container.log")
	if err != nil {
		return Dataset{}, err
	}
	containerLines, err := readContainerLines(containerPath)
	if err != nil {
		return Dataset{}, fmt.Errorf("load container log for sandbox %q: %w", s.target, err)
	}

	executionsPath, err := sandboxFilePath(s.root, s.target, "executions")
	if err != nil {
		return Dataset{}, err
	}
	executions, err := loadExecutionRuns(executionsPath)
	if err != nil {
		return Dataset{}, fmt.Errorf("load execution logs for sandbox %q: %w", s.target, err)
	}

	return Dataset{
		Target:         s.target,
		ContainerLines: containerLines,
		Executions:     executions,
	}, nil
}

func loadExecutionRuns(path string) ([]ExecutionRun, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}

	executions := make([]ExecutionRun, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".ndjson" {
			continue
		}

		fullPath := filepath.Join(path, entry.Name())
		events, err := LoadExecutionEventsFile(fullPath)
		if err != nil {
			return nil, err
		}

		id := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		executions = append(executions, BuildExecutionRun(id, events))
	}

	sortExecutionRuns(executions)
	return executions, nil
}

func readContainerLines(path string) (lines []string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), scannerBufferSize)
	lines = make([]string, 0)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return lines, nil
}

func sandboxFilePath(root, target, name string) (string, error) {
	if filepath.IsAbs(target) {
		return "", fmt.Errorf(invalidSandboxTargetError, target)
	}

	if target == "" {
		return "", fmt.Errorf(invalidSandboxTargetError, target)
	}

	cleanTarget := filepath.Clean(target)
	if cleanTarget != target || cleanTarget == "." || cleanTarget == ".." {
		return "", fmt.Errorf(invalidSandboxTargetError, target)
	}

	baseRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}

	path := filepath.Join(baseRoot, target, name)
	rel, err := filepath.Rel(baseRoot, path)
	if err != nil {
		return "", err
	}

	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf(invalidSandboxTargetError, target)
	}

	return path, nil
}
