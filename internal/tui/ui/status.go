// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func Pill(status string) string { return PillAt(status, 14) }

func PillAt(status string, width int) string {
	glyph, style := classifyStatus(status)
	label := glyph + " " + status
	padded := padAnsi(label, width)
	return style.Render(padded)
}

func PlainPill(status string) string {
	glyph, style := classifyStatus(status)
	return style.Render(glyph + " " + status)
}

func StateIcon(status string) string {
	glyph, style := classifyStatus(status)
	return style.Render(glyph)
}

func classifyStatus(status string) (string, lipgloss.Style) {
	sev := Classify(status)
	return sev.Glyph(), sev.Style()
}

func padAnsi(value string, width int) string {
	if Width(value) >= width {
		return value
	}
	return value + strings.Repeat(" ", width-Width(value))
}
