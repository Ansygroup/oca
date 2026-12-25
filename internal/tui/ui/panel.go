// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "github.com/charmbracelet/lipgloss"

type Panel struct {
	Title     string
	TitleRule bool
	Body      string
	Footer    string
	Width     int
	Height    int
	Focused   bool
}

func (p Panel) View() string {
	width := p.Width
	if width <= 0 {
		width = lipgloss.Width(p.Body) + 4
	}
	inner := maxInt(1, width-4)
	styleWidth := maxInt(1, width-2)

	var titleLines []string
	if p.Title != "" {
		if p.TitleRule {
			titleLines = linesOf(TableTitle(p.Title, inner))
		} else {
			titleLines = linesOf(styles.PanelTitle.Render(p.Title))
		}
	}
	bodyLines := linesOf(p.Body)
	var footerLines []string
	if p.Footer != "" {
		footerLines = linesOf(styles.Mute.Render(p.Footer))
	}
	if p.Height > 0 {
		titleLines, bodyLines, footerLines = fitPanelLines(titleLines, bodyLines, footerLines, maxInt(1, p.Height-2))
	}

	style := styles.Panel
	if p.Focused {
		style = styles.PanelFocused
	}
	style = style.Width(styleWidth)
	if p.Height > 0 {
		style = style.Height(maxInt(1, p.Height-2))
	}
	return style.Render(joinPanelLines(titleLines, bodyLines, footerLines))
}
