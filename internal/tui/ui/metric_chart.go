// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"math"
	"strings"
)

type MetricChart struct {
	Data       []float64
	Width      int
	Rows       int
	Tone       Tone
	Format     func(float64) string
	LabelWidth int
	EndLabel   string
	StartLabel string
}

type CompositeMetricChart struct {
	LineData   []float64
	BarData    []float64
	Width      int
	Rows       int
	LabelWidth int
	LineTone   Tone
	BarTone    Tone
	EndLabel   string
	StartLabel string
	BarLabel   string
}

func (c MetricChart) View() string {
	rows := maxInt(1, c.Rows)
	width := maxInt(1, c.Width)
	series := downsampleMetricMax(c.Data, width)
	labelMax := maxMetricValue(series)
	chartMax := labelMax
	if chartMax <= 0 {
		chartMax = 1
	}
	format := c.Format
	if format == nil {
		format = func(value float64) string { return fmt.Sprintf("%.0f", value) }
	}
	labelW := c.LabelWidth
	if labelW <= 0 {
		labelW = 6
	}
	endLabel := firstNonEmpty(c.EndLabel, "now")
	startLabel := firstNonEmpty(c.StartLabel, "60s")
	chartLines := metricChartLines(series, rows, chartMax)

	var b strings.Builder
	for row := 0; row < rows; row++ {
		label := ""
		if row == 0 {
			label = format(labelMax)
		}
		b.WriteString(Muted(PadLeft(label, labelW) + " │"))
		b.WriteString(Text(chartLines[row], c.Tone))
		if row == 0 {
			b.WriteString(Muted(" " + endLabel))
		}
		if row < rows-1 {
			b.WriteString("\n")
		}
	}
	b.WriteString("\n")
	b.WriteString(Muted(PadLeft("0", labelW) + " └" + strings.Repeat("─", len(series)) + " " + startLabel))
	return b.String()
}

func (c CompositeMetricChart) View() string {
	config := c.compositeConfig()
	line := sampleMetricLine(c.LineData, config.width)
	lineMax := maxMetricValue(line)
	if lineMax <= 0 {
		lineMax = 1
	}
	cells := compositeMetricCells(line, lineMax, config.lineRows, config.width, config.lineTone)
	lineView := renderCompositeMetricLine(cells, config)
	bars := metricBarLines(sampleMetricBars(c.BarData, config.width), config.barRows)
	return lineView + renderCompositeMetricBars(bars, config)
}

type compositeMetricConfig struct {
	width      int
	labelWidth int
	lineRows   int
	barRows    int
	lineTone   Tone
	barTone    Tone
	endLabel   string
	startLabel string
	barLabel   string
}

func (c CompositeMetricChart) compositeConfig() compositeMetricConfig {
	rows := maxInt(5, c.Rows)
	labelWidth := c.LabelWidth
	if labelWidth <= 0 {
		labelWidth = 6
	}
	lineTone := c.LineTone
	if lineTone == ToneText {
		lineTone = ToneAccent
	}
	barTone := c.BarTone
	if barTone == ToneText {
		barTone = ToneSuccess
	}
	barRows := minInt(3, maxInt(1, rows/4))
	return compositeMetricConfig{
		width:      maxInt(1, c.Width),
		labelWidth: labelWidth,
		lineRows:   maxInt(3, rows-barRows),
		barRows:    barRows,
		lineTone:   lineTone,
		barTone:    barTone,
		endLabel:   firstNonEmpty(c.EndLabel, "now"),
		startLabel: firstNonEmpty(c.StartLabel, "60s"),
		barLabel:   firstNonEmpty(c.BarLabel, "traffic volume"),
	}
}

func compositeMetricCells(line []float64, lineMax float64, lineRows, width int, tone Tone) [][]metricCell {
	cells := make([][]metricCell, lineRows)
	for row := range cells {
		cells[row] = make([]metricCell, width)
	}
	var lastCol, lastRow int
	hasLast := false
	for col, value := range line {
		if value <= 0 {
			hasLast = false
			continue
		}
		row := metricLineRow(value, lineMax, lineRows)
		if hasLast {
			drawMetricLine(cells, lastCol, lastRow, col, row, tone)
		}
		setMetricCell(cells, col, row, '●', tone)
		lastCol, lastRow = col, row
		hasLast = true
	}
	return cells
}

func renderCompositeMetricLine(cells [][]metricCell, config compositeMetricConfig) string {
	var b strings.Builder
	for row := 0; row < config.lineRows; row++ {
		renderCompositeMetricRow(&b, cells[row], row, config)
	}
	return b.String()
}

func renderCompositeMetricRow(b *strings.Builder, cells []metricCell, row int, config compositeMetricConfig) {
	lastRow := row == config.lineRows-1
	axisRune := "│"
	if lastRow {
		axisRune = "└"
	}
	b.WriteString(Muted(PadLeft(metricAxisLabel(row, config.lineRows), config.labelWidth) + axisRune))
	for _, cell := range cells {
		b.WriteString(renderCompositeMetricCell(cell, lastRow))
	}
	if row == 0 {
		b.WriteString(Muted(" " + config.endLabel))
	}
	if lastRow {
		b.WriteString(Muted(" " + config.startLabel))
	}
	b.WriteByte('\n')
}

func renderCompositeMetricCell(cell metricCell, lastRow bool) string {
	if cell.set {
		return Text(string(cell.glyph), cell.tone)
	}
	if lastRow {
		return Muted("─")
	}
	return " "
}

func renderCompositeMetricBars(bars []string, config compositeMetricConfig) string {
	var b strings.Builder
	for row, line := range bars {
		label := ""
		if row == 0 {
			label = config.barLabel
		}
		b.WriteString(Muted(PadLeft(label, config.labelWidth) + " "))
		b.WriteString(Text(line, config.barTone))
		if row < len(bars)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

type metricCell struct {
	glyph rune
	tone  Tone
	set   bool
}

func metricLineRow(value, maxV float64, rows int) int {
	scaled := value / maxV
	if scaled > 1 {
		scaled = 1
	}
	if scaled < 0 {
		scaled = 0
	}
	if rows <= 1 {
		return 0
	}
	return rows - 1 - int(math.Round(scaled*float64(rows-1)))
}

func drawMetricLine(cells [][]metricCell, x0, y0, x1, y1 int, tone Tone) {
	if x1 <= x0 {
		return
	}
	for col := x0; col <= x1; col++ {
		t := float64(col-x0) / float64(x1-x0)
		row := int(math.Round(float64(y0) + t*float64(y1-y0)))
		glyph := '─'
		if y1 < y0 {
			glyph = '╱'
		} else if y1 > y0 {
			glyph = '╲'
		}
		setMetricCell(cells, col, row, glyph, tone)
	}
}

func setMetricCell(cells [][]metricCell, col, row int, glyph rune, tone Tone) {
	if row < 0 || row >= len(cells) || col < 0 || col >= len(cells[row]) {
		return
	}
	cells[row][col] = metricCell{glyph: glyph, tone: tone, set: true}
}

func metricAxisLabel(row, rows int) string {
	if rows <= 1 {
		return "0%"
	}
	switch row {
	case 0:
		return "100%"
	case rows / 2:
		return "50%"
	case rows - 1:
		return "0%"
	default:
		return ""
	}
}

func metricChartLines(series []float64, rows int, maxV float64) []string {
	rows = maxInt(1, rows)
	width := maxInt(1, len(series))
	if maxV <= 0 {
		maxV = 1
	}
	lines := make([][]rune, rows)
	for row := range lines {
		lines[row] = []rune(strings.Repeat(" ", width))
	}
	for col, value := range series {
		if value <= 0 {
			continue
		}
		scaled := value / maxV
		if scaled > 1 {
			scaled = 1
		}
		row := rows - 1
		if rows > 1 {
			row = rows - 1 - int(math.Round(scaled*float64(rows-1)))
		}
		lines[row][col] = '⠂'
	}

	out := make([]string, rows)
	for row := range out {
		out[row] = string(lines[row])
	}
	return out
}

func downsampleMetricMax(data []float64, width int) []float64 {
	if width <= 0 {
		return nil
	}
	if len(data) == 0 {
		return make([]float64, width)
	}
	if len(data) <= width {
		out := make([]float64, width)
		copy(out[width-len(data):], data)
		return out
	}
	out := make([]float64, width)
	for i := range out {
		start := i * len(data) / width
		end := (i + 1) * len(data) / width
		if end <= start {
			end = start + 1
		}
		for _, value := range data[start:end] {
			if value > out[i] {
				out[i] = value
			}
		}
	}
	return out
}

func sampleMetricLine(data []float64, width int) []float64 {
	if width <= 0 {
		return nil
	}
	if len(data) == 0 {
		return make([]float64, width)
	}
	if len(data) == 1 {
		out := make([]float64, width)
		for i := range out {
			out[i] = data[0]
		}
		return out
	}
	if len(data) <= width {
		out := make([]float64, width)
		for i := range out {
			position := float64(i) * float64(len(data)-1) / float64(width-1)
			left := int(math.Floor(position))
			right := int(math.Ceil(position))
			if right >= len(data) {
				right = len(data) - 1
			}
			fraction := position - float64(left)
			out[i] = data[left] + (data[right]-data[left])*fraction
		}
		return out
	}
	return downsampleMetricMax(data, width)
}

func sampleMetricBars(data []float64, width int) []float64 {
	if width <= 0 {
		return nil
	}
	if len(data) == 0 {
		return make([]float64, width)
	}
	if len(data) > width {
		return downsampleMetricMax(data, width)
	}
	out := make([]float64, width)
	if len(data) == 1 {
		out[width-1] = data[0]
		return out
	}
	for i, value := range data {
		col := int(math.Round(float64(i) * float64(width-1) / float64(len(data)-1)))
		if value > out[col] {
			out[col] = value
		}
	}
	return out
}

func metricBarLines(data []float64, rows int) []string {
	rows = maxInt(1, rows)
	width := maxInt(1, len(data))
	maxV := maxMetricValue(data)
	if maxV <= 0 {
		out := make([]string, rows)
		for row := range out {
			out[row] = strings.Repeat(" ", width)
		}
		return out
	}
	lines := make([][]rune, rows)
	for row := range lines {
		lines[row] = []rune(strings.Repeat(" ", width))
	}
	for col, value := range data {
		if value <= 0 {
			continue
		}
		height := int(math.Ceil(value / maxV * float64(rows)))
		if height < 1 {
			height = 1
		}
		if height > rows {
			height = rows
		}
		for row := rows - height; row < rows; row++ {
			lines[row][col] = '█'
		}
	}
	out := make([]string, rows)
	for row := range out {
		out[row] = string(lines[row])
	}
	return out
}

func maxMetricValue(values []float64) float64 {
	maxV := 0.0
	for _, value := range values {
		if value > maxV {
			maxV = value
		}
	}
	return maxV
}
