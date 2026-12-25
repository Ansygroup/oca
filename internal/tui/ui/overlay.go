// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func Overlay(width int, body string) string {
	return styles.Overlay.Width(width).Render(body)
}

func DimText(value string) string {
	return styles.Dim.Render(ansi.Strip(value))
}

func Composite(base, overlay string, width, height int) string {
	if width <= 0 || height <= 0 || overlay == "" {
		return base
	}
	ow, oh := lipgloss.Width(overlay), lipgloss.Height(overlay)
	if ow > width || oh > height {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, overlay)
	}
	baseLines := strings.Split(base, "\n")
	for len(baseLines) < height {
		baseLines = append(baseLines, "")
	}
	if len(baseLines) > height {
		baseLines = baseLines[:height]
	}
	for i := range baseLines {
		baseLines[i] = padWidth(baseLines[i], width)
	}
	x, y := (width-ow)/2, (height-oh)/2
	for i, line := range strings.Split(overlay, "\n") {
		left := ansi.Cut(baseLines[y+i], 0, x)
		right := ansi.Cut(baseLines[y+i], x+ow, width)
		baseLines[y+i] = left + padWidth(line, ow) + right
	}
	return strings.Join(baseLines, "\n")
}

func padWidth(value string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ansi.StringWidth(value)
	if w == width {
		return value
	}
	if w > width {
		return ansi.Truncate(value, width, "")
	}
	return value + strings.Repeat(" ", width-w)
}
