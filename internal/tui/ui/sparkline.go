// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/NimbleMarkets/ntcharts/v2/sparkline"
	"github.com/charmbracelet/lipgloss"
)

func Sparkline(data []float64, width, height int, style lipgloss.Style) string {
	return renderNTSparkline(data, width, height, style, false)
}

func BrailleSparkline(data []float64, width, height int, style lipgloss.Style) string {
	return renderNTSparkline(data, width, height, style, true)
}

func renderNTSparkline(data []float64, width, height int, style lipgloss.Style, braille bool) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	maxV := maxSparklineValue(data)
	chart := sparkline.New(
		width,
		height,
		sparkline.WithMaxValue(maxV),
		sparkline.WithNoAutoMaxValue(),
		sparkline.WithData(data),
	)
	if braille {
		chart.DrawBraille()
	} else {
		chart.DrawColumnsOnly()
	}
	return style.Render(strings.TrimRight(chart.View(), "\n"))
}

func maxSparklineValue(data []float64) float64 {
	maxV := 1.0
	for _, value := range data {
		if value > maxV {
			maxV = value
		}
	}
	return maxV
}
