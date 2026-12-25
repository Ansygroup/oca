// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"github.com/charmbracelet/bubbles/progress"
	tea "github.com/charmbracelet/bubbletea"
)

type Progress struct {
	m progress.Model
}

func NewProgress() Progress {
	model := progress.New(
		progress.WithGradient("#82c91e", "#00c2c7"),
		progress.WithFillCharacters('#', '-'),
		progress.WithoutPercentage(),
	)
	return Progress{m: model}
}

func (p Progress) Update(msg tea.Msg) (Progress, tea.Cmd) {
	model, cmd := p.m.Update(msg)
	if updated, ok := model.(progress.Model); ok {
		p.m = updated
	}
	return p, cmd
}

func (p Progress) SetPercent(percent float64) (Progress, tea.Cmd) {
	cmd := p.m.SetPercent(percent)
	return p, cmd
}

func (p Progress) WithWidth(width int) Progress {
	p.m.Width = maxInt(1, width)
	return p
}

func (p Progress) View() string {
	return p.m.View()
}

func IsProgressMsg(msg tea.Msg) bool {
	_, ok := msg.(progress.FrameMsg)
	return ok
}
