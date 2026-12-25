// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type Pane struct {
	Content string
	Width   int
}

type Columns struct {
	Panes      []Pane
	Width      int
	Gap        int
	StackBelow int
}

func (c Columns) View() string {
	if len(c.Panes) == 0 {
		return ""
	}
	if c.StackBelow > 0 && c.Width < c.StackBelow {
		parts := make([]string, 0, len(c.Panes))
		for _, pane := range c.Panes {
			parts = append(parts, pane.Content)
		}
		return lipgloss.JoinVertical(lipgloss.Left, parts...)
	}

	gap := maxInt(0, c.Gap)
	parts := make([]string, 0, len(c.Panes))
	for i, pane := range c.Panes {
		content := pane.Content
		if pane.Width > lipgloss.Width(content) {
			content = lipgloss.NewStyle().Width(pane.Width).Render(content)
		}
		if i < len(c.Panes)-1 {
			content = padLinesRight(content, gap)
		}
		parts = append(parts, content)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, parts...)
}

func Stack(parts ...string) string {
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func Height(s string) int {
	return lipgloss.Height(s)
}

func Width(s string) int {
	return lipgloss.Width(s)
}

// Fit clamps a rendered block to width×height so it can never overflow the
// terminal: every line is truncated to width and only the first height lines
// are kept. It is ANSI-aware and leaves in-bounds content untouched.
func Fit(s string, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, line := range lines {
		if lipgloss.Width(line) > width {
			lines[i] = Truncate(line, width)
		}
	}
	return strings.Join(lines, "\n")
}
