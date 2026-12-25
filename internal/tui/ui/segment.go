// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

type SegmentBox struct {
	Label    string
	Class    string
	X        int
	Y        int
	Width    int
	Height   int
	Selected bool
}

type SegmentOverlay struct {
	Title    string
	Width    int
	Height   int
	Segments []SegmentBox
}

func (o SegmentOverlay) View() string {
	width := maxInt(8, o.Width)
	height := maxInt(3, o.Height)
	grid := makeRuneGrid(width, height)
	drawFrameBox(grid, 0, 0, width-1, height-1, false)
	if o.Title != "" {
		writeString(grid, 2, 0, "┤ "+o.Title+" ├")
	}
	for _, segment := range o.Segments {
		drawSegmentBox(grid, segment)
	}

	lines := make([]string, 0, len(grid))
	for _, row := range grid {
		lines = append(lines, Plain(string(row)))
	}
	return strings.Join(lines, "\n")
}

func makeRuneGrid(width, height int) [][]rune {
	grid := make([][]rune, height)
	for y := range grid {
		row := make([]rune, width)
		for x := range row {
			row[x] = ' '
		}
		grid[y] = row
	}
	return grid
}

func drawSegmentBox(grid [][]rune, segment SegmentBox) {
	width := segment.Width
	if width < 2 {
		width = 2
	}
	height := segment.Height
	if height < 1 {
		height = 1
	}
	drawFrameBox(grid, segment.X, segment.Y, segment.X+width-1, segment.Y+height-1, segment.Selected)
	writeString(grid, segment.X+1, segment.Y, segment.Label)
}

func drawFrameBox(grid [][]rune, x1, y1, x2, y2 int, selected bool) {
	if y1 < 0 || y2 >= len(grid) {
		return
	}
	rowW := len(grid[0])
	if x1 < 0 || x2 >= rowW {
		return
	}
	tl, tr, bl, br := '┌', '┐', '└', '┘'
	hl, vl := '─', '│'
	if selected {
		tl, tr, bl, br = '╭', '╮', '╰', '╯'
	}
	grid[y1][x1] = tl
	grid[y1][x2] = tr
	grid[y2][x1] = bl
	grid[y2][x2] = br
	for x := x1 + 1; x < x2; x++ {
		grid[y1][x] = hl
		grid[y2][x] = hl
	}
	for y := y1 + 1; y < y2; y++ {
		grid[y][x1] = vl
		grid[y][x2] = vl
	}
}

func writeString(grid [][]rune, x, y int, value string) {
	if y < 0 || y >= len(grid) {
		return
	}
	row := grid[y]
	for i, r := range value {
		if x+i >= len(row) {
			return
		}
		row[x+i] = r
	}
}
