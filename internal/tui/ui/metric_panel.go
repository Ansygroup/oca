// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

type MetricPanelChart struct {
	Heading  string
	Data     []float64
	Tone     Tone
	Format   func(float64) string
	Rows     int
	Optional bool
}

type MetricPanel struct {
	Title      string
	Summary    string
	Charts     []MetricPanelChart
	Width      int
	Height     int
	ChartWidth int
}

func (p MetricPanel) View() string {
	inner := PanelInnerWidth(p.Width)
	charts := requiredMetricCharts(p.Charts)
	bodyRows := maxInt(1, p.Height-3)
	showSummary := p.Summary != "" && bodyRows >= len(charts)*3+1
	chartRows := p.chartRows(bodyRows, len(charts), showSummary)
	usedRows := 0

	var b strings.Builder
	if showSummary {
		b.WriteString(Plain(FitText(p.Summary, inner)))
		usedRows++
	}
	for i, chart := range charts {
		if i > 0 || showSummary {
			b.WriteString("\n")
		}
		b.WriteString(p.renderChart(chart, chartRows, inner))
		usedRows += chartRows + 2
	}
	for _, chart := range p.Charts {
		if !chart.Optional {
			continue
		}
		rows := chart.Rows
		if rows <= 0 {
			rows = 1
		}
		if bodyRows-usedRows < rows+2 {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p.renderChart(chart, rows, inner))
		usedRows += rows + 2
	}
	return Panel{Title: FitText(p.Title, inner), Body: b.String(), Width: p.Width, Height: p.Height}.View()
}

func (p MetricPanel) chartRows(bodyRows, chartCount int, showSummary bool) int {
	if chartCount <= 0 {
		return 1
	}
	fixedRows := chartCount * 2
	if showSummary {
		fixedRows++
	}
	return clampInt((bodyRows-fixedRows)/chartCount, 1, 3)
}

func (p MetricPanel) renderChart(chart MetricPanelChart, rows, inner int) string {
	width := p.ChartWidth
	if width <= 0 {
		width = maxInt(1, inner-14)
	}
	if chart.Tone == ToneText {
		chart.Tone = ToneAccent
	}
	var b strings.Builder
	b.WriteString(Muted(FitText(chart.Heading, inner)))
	b.WriteString("\n")
	b.WriteString(MetricChart{Data: chart.Data, Width: width, Rows: rows, Tone: chart.Tone, Format: chart.Format}.View())
	return b.String()
}

func requiredMetricCharts(charts []MetricPanelChart) []MetricPanelChart {
	out := make([]MetricPanelChart, 0, len(charts))
	for _, chart := range charts {
		if !chart.Optional {
			out = append(out, chart)
		}
	}
	return out
}
