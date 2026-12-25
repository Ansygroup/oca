// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

func tableTop(count, selected, top, height int) int {
	if count == 0 {
		return 0
	}
	page := count
	if height > 1 {
		page = height - 1
	}
	maxTop := maxInt(0, count-page)
	top = clampInt(top, 0, maxTop)
	if selected < top {
		top = selected
	} else if selected >= top+page {
		top = selected - page + 1
	}
	return clampInt(top, 0, maxTop)
}

func listPageSize(count, height int) int {
	if height <= 1 {
		return maxInt(1, count)
	}
	return maxInt(1, height-1)
}

func linesOf(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, "\n")
}

func fitPanelLines(title, body, footer []string, height int) ([]string, []string, []string) {
	if height <= 0 {
		return nil, nil, nil
	}
	fixed := len(title) + len(footer)
	if fixed > height {
		lines := append(append([]string{}, title...), body...)
		lines = append(lines, footer...)
		return nil, firstLines(lines, height), nil
	}
	body = firstLines(body, height-fixed)
	return title, body, footer
}

func firstLines(lines []string, height int) []string {
	if height <= 0 || len(lines) == 0 {
		return nil
	}
	if len(lines) <= height {
		return lines
	}
	return lines[:height]
}

func joinPanelLines(groups ...[]string) string {
	var lines []string
	for _, group := range groups {
		lines = append(lines, group...)
	}
	return strings.Join(lines, "\n")
}

func padLinesRight(value string, width int) string {
	if width <= 0 || value == "" {
		return value
	}
	pad := strings.Repeat(" ", width)
	lines := strings.Split(value, "\n")
	for i := range lines {
		lines[i] += pad
	}
	return strings.Join(lines, "\n")
}

func fitBlockWidth(value string, width int) string {
	if width <= 0 || value == "" {
		return value
	}
	lines := strings.Split(value, "\n")
	for i := range lines {
		lines[i] = padWidth(lines[i], width)
	}
	return strings.Join(lines, "\n")
}

func FitText(s string, width int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if width <= 0 {
		return ""
	}
	if Width(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	for _, r := range s {
		if Width(b.String()+string(r)+"…") > width {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + "…"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func clampInt(value, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if value < lo {
		return lo
	}
	if value > hi {
		return hi
	}
	return value
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
