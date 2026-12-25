// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package tui exposes the NOCA operator TUI entry point.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/app"
	"ansy/oca/internal/tui/state"
)

type Options struct {
	Binary   string
	BaseArgs []string
}

// Run launches the NOCA operator TUI. When no backend is supplied, the TUI
// starts with an empty state shell and reports live operations as unavailable.
func Run(ctx context.Context, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go func() {
		select {
		case <-sigs:
			cancel()
		case <-ctx.Done():
		}
	}()

	runtime := state.NewRuntime(state.RuntimeOptions{
		Binary:   opts.Binary,
		BaseArgs: opts.BaseArgs,
	})
	go runtime.Run(ctx)

	program := tea.NewProgram(
		app.New(runtime),
		tea.WithContext(ctx),
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)

	if _, err := program.Run(); err != nil && !errors.Is(err, tea.ErrProgramKilled) {
		return fmt.Errorf("tui exited: %w", err)
	}
	return nil
}
