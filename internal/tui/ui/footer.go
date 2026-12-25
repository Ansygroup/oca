// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type Footer struct {
	Brand    string
	Bindings []KeyHint
	// LeftSuffix renders after the bindings, separated by spacing. Used for
	// persistent connection/build status that belongs on the left so the
	// right edge stays free for transient signals (clock, toasts, etc.).
	LeftSuffix string
	Status     string
	Context    string
}

func (f Footer) View(width int) string {
	rule := styles.Separator(width)
	left := ""
	if brand := strings.TrimSpace(f.Brand); brand != "" {
		left = styles.Brand.Render(brand)
	}
	if bindings := renderBindings(f.Bindings); bindings != "" {
		if left == "" {
			left = bindings
		} else {
			left += "  " + bindings
		}
	}
	if suffix := strings.TrimSpace(f.LeftSuffix); suffix != "" {
		styled := styles.Mute.Render(suffix)
		if left == "" {
			left = styled
		} else {
			left = left + "  " + styled
		}
	}
	right := styles.Mute.Render(f.Status)
	lines := []string{
		rule,
		footerLine(left, right, width),
	}
	if context := strings.TrimSpace(f.Context); context != "" {
		lines = append(lines, footerLine(styles.Mute.Render(context), "", width))
	}
	return fitBlockWidth(strings.Join(lines, "\n"), width)
}

func footerLine(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	rightSide := ""
	if strings.TrimSpace(ansi.Strip(right)) != "" {
		rightSide = right + " "
	}
	leftBudget := width - ansi.StringWidth(rightSide) - 2
	if leftBudget < 0 {
		return padWidth(ansi.Truncate(rightSide, width, ""), width)
	}
	if ansi.StringWidth(left) > leftBudget {
		left = ansi.Truncate(left, leftBudget, "")
	}
	leftSide := ""
	if left != "" {
		leftSide = " " + left
	}
	return joinLine(leftSide, rightSide, width)
}

func renderBindings(hints []KeyHint) string {
	var b strings.Builder
	for i, hint := range hints {
		if i > 0 {
			b.WriteString("  ")
		}
		b.WriteString(styles.KeyHint.Render(hint.Key))
		b.WriteString(" ")
		b.WriteString(styles.KeyDesc.Render(hint.Desc))
	}
	return b.String()
}
