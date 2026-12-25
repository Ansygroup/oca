// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"fmt"
	"strings"
)

func (b *CLIBackend) RunOperation(ctx context.Context, op Operation, progress ProgressFunc) (OperationResult, error) {
	steps := op.EffectiveSteps()
	if len(steps) == 0 {
		return OperationResult{}, fmt.Errorf("operation %q has no steps", op.ID)
	}

	var data []byte
	for _, step := range steps {
		if len(step.Args) == 0 {
			return OperationResult{Output: data}, fmt.Errorf("operation %q has an empty step", op.ID)
		}
		args := append([]string{}, step.Args...)
		if step.JSON {
			args = append([]string{"--output", "json"}, args...)
		}
		var err error
		data, err = b.runOperationStep(ctx, progress, op.StreamOutput, step, args)
		if err != nil {
			return OperationResult{Output: data}, err
		}
		if step.JSON && strings.TrimSpace(string(data)) == "" {
			return OperationResult{Output: data}, fmt.Errorf("operation %q returned empty JSON output", op.ID)
		}
	}
	return OperationResult{Output: data}, nil
}

func (b *CLIBackend) runOperationStep(ctx context.Context, progress ProgressFunc, streamOutput bool, step OperationStep, args []string) ([]byte, error) {
	if step.Stdin != "" {
		return b.runCLIWithStdin(ctx, progress, step.Stdin, args...)
	}
	if streamOutput && !step.JSON {
		return b.runCLIStreaming(ctx, progress, args...)
	}
	return b.runCLI(ctx, progress, args...)
}
