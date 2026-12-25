// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package openshell

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type CommandRunner interface {
	Run(context.Context, ...string) (Result, error)
}

// ListSandboxes follows opaque continuation tokens; short pages are not EOF.
func ListSandboxes(ctx context.Context, rt CommandRunner, scope ...string) (Result, error) {
	all := make([]json.RawMessage, 0)
	token := ""
	seen := map[string]bool{}
	for {
		args := append(append([]string{}, scope...), "sandbox", "list", "--all-workspaces", "--page-size", "100", "--output", "json")
		if token != "" {
			args = append(args, "--page-token", token)
		}
		result, err := rt.Run(ctx, args...)
		if err != nil {
			return result, err
		}
		var page struct {
			Sandboxes []json.RawMessage `json:"sandboxes"`
			Next      string            `json:"next_page_token"`
		}
		if err := json.Unmarshal([]byte(result.Stdout), &page); err != nil || page.Sandboxes == nil {
			return result, fmt.Errorf("invalid sandbox inventory envelope")
		}
		all = append(all, page.Sandboxes...)
		if page.Next == "" {
			break
		}
		if seen[page.Next] {
			return result, fmt.Errorf("repeated sandbox continuation token")
		}
		seen[page.Next] = true
		token = page.Next
	}
	data, err := json.Marshal(struct {
		Sandboxes []json.RawMessage `json:"sandboxes"`
	}{all})
	return Result{Stdout: string(data)}, err
}

// WaitSandboxDeletion waits only when the CLI reports Accepted. Completed and
// AlreadyAbsent are terminal outcomes in the pinned CLI contract.
func WaitSandboxDeletion(ctx context.Context, rt CommandRunner, result Result, name string, scope ...string) error {
	if !strings.Contains(result.Stdout, "deletion accepted; cleanup is pending") {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	// Absence is the expected terminal result, not a user-facing error.
	run := rt.Run
	if quiet, ok := rt.(interface {
		RunQuiet(context.Context, ...string) (Result, error)
	}); ok {
		run = quiet.RunQuiet
	}
	for {
		args := append(append([]string{}, scope...), "sandbox", "get", name, "--output", "json")
		out, err := run(ctx, args...)
		if err != nil {
			message := strings.ToLower(out.Stderr + " " + err.Error())
			if strings.Contains(message, "sandbox not found") || strings.Contains(message, "sandbox was not found") ||
				strings.Contains(message, "sandbox '"+strings.ToLower(name)+"' not found") || strings.Contains(message, "sandbox \""+strings.ToLower(name)+"\" not found") {
				return nil
			}
			return fmt.Errorf("verify sandbox deletion: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("sandbox %s cleanup incomplete: %w", name, ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}
