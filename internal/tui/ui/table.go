// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

type Column struct {
	Title string
	Width int
}

type Row []string

func TableTitle(title string, width int) string {
	if width < 1 {
		width = 1
	}
	return styles.PanelTitle.Render(title) + "\n" + styles.Separator(width)
}

func RenderTable(cols []Column, rows []Row, selected int) string {
	var b strings.Builder
	b.WriteString(renderHeader(cols))
	b.WriteString("\n")
	for i, row := range rows {
		line := renderRow(cols, row)
		if i == selected {
			line = styles.TableRowSelected.Render(line)
		} else {
			line = styles.TableRow.Render(line)
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func RenderCursorTable(cols []Column, rows []Row, selected int) string {
	var b strings.Builder
	b.WriteString("  ")
	b.WriteString(renderHeader(cols))
	b.WriteString("\n")
	for i, row := range rows {
		marker := "  "
		if i == selected {
			marker = styles.Cursor.Render("› ")
		}
		b.WriteString(marker)
		b.WriteString(styles.TableRow.Render(renderRow(cols, row)))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderHeader(cols []Column) string {
	parts := make([]string, len(cols))
	for i, col := range cols {
		parts[i] = styles.Pad(col.Title, col.Width)
	}
	return styles.TableHeader.Render(strings.Join(parts, " "))
}

func renderRow(cols []Column, row Row) string {
	parts := make([]string, len(cols))
	for i, col := range cols {
		value := ""
		if i < len(row) {
			value = row[i]
		}
		parts[i] = padVisible(value, col.Width)
	}
	return strings.Join(parts, " ")
}

func padVisible(value string, width int) string {
	visibleWidth := Width(value)
	if visibleWidth >= width {
		return Truncate(value, width)
	}
	return value + strings.Repeat(" ", width-visibleWidth)
}
