// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

type Spinner struct {
	m spinner.Model
}

func newSpinner() Spinner {
	model := spinner.New()
	model.Spinner = spinner.Dot
	model.Style = styles.StatusOk
	return Spinner{m: model}
}

func (s Spinner) Init() tea.Cmd { return s.m.Tick }

func (s Spinner) Update(msg tea.Msg) (Spinner, tea.Cmd) {
	var cmd tea.Cmd
	s.m, cmd = s.m.Update(msg)
	return s, cmd
}

func (s Spinner) View() string { return s.m.View() }

func (s Spinner) Tick() tea.Cmd { return s.m.Tick }

func IsSpinnerMsg(msg tea.Msg) bool {
	_, ok := msg.(spinner.TickMsg)
	return ok
}
