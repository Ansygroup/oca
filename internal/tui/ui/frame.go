// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

type Frame struct {
	Title string
	Lines []string
	Width int
}

func (f Frame) View() string {
	width := maxInt(2, f.Width)
	inner := maxInt(0, width-2)

	lines := make([]string, 0, len(f.Lines)+2)
	lines = append(lines, frameTop(f.Title, inner))
	for _, line := range f.Lines {
		lines = append(lines, "│"+padWidth(Truncate(line, inner), inner)+"│")
	}
	lines = append(lines, "└"+strings.Repeat("─", inner)+"┘")
	return strings.Join(lines, "\n")
}

func frameTop(title string, inner int) string {
	if inner <= 0 {
		return "┌┐"
	}
	label := ""
	if strings.TrimSpace(title) != "" {
		label = "─ " + title + " "
	}
	label = Truncate(label, inner)
	return "┌" + label + strings.Repeat("─", maxInt(0, inner-Width(label))) + "┐"
}
