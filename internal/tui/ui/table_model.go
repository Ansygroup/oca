// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import tea "github.com/charmbracelet/bubbletea"

type Table struct {
	Columns  []Column
	Rows     []Row
	Selected int
	Top      int
	Height   int
	Cursor   bool
	Wrap     bool
	Empty    string
}

type TableAction struct {
	Moved     bool
	Activated bool
	Row       Row
	Index     int
}

func NewTable(columns []Column, rows []Row) Table {
	return Table{Columns: columns, Rows: rows, Cursor: true}
}

func (t Table) View() string {
	if len(t.Rows) == 0 {
		if t.Empty != "" {
			return styles.Mute.Render(t.Empty)
		}
		return ""
	}
	rows, selected := t.visibleRows()
	if t.Cursor {
		return RenderCursorTable(t.Columns, rows, selected)
	}
	return RenderTable(t.Columns, rows, selected)
}

func (t Table) Update(msg tea.Msg) (Table, TableAction) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return t, TableAction{}
	}
	switch km.String() {
	case "up", "k":
		return t.Move(-1), TableAction{Moved: true}
	case "down", "j":
		return t.Move(1), TableAction{Moved: true}
	case "pgup":
		return t.Move(-t.pageSize()), TableAction{Moved: true}
	case "pgdown":
		return t.Move(t.pageSize()), TableAction{Moved: true}
	case "home":
		return t.Select(0), TableAction{Moved: true}
	case "end":
		return t.Select(len(t.Rows) - 1), TableAction{Moved: true}
	case "enter":
		row, ok := t.SelectedRow()
		if !ok {
			return t, TableAction{}
		}
		return t, TableAction{Activated: true, Row: row, Index: t.Selected}
	default:
		return t, TableAction{}
	}
}

func (t Table) Move(delta int) Table {
	if len(t.Rows) == 0 {
		t.Selected = 0
		t.Top = 0
		return t
	}
	if t.Selected < 0 {
		t.Selected = 0
	}
	next := t.Selected + delta
	if t.Wrap {
		next = (next%len(t.Rows) + len(t.Rows)) % len(t.Rows)
	}
	return t.Select(next)
}

func (t Table) Select(index int) Table {
	if len(t.Rows) == 0 {
		t.Selected = 0
		t.Top = 0
		return t
	}
	t.Selected = clampInt(index, 0, len(t.Rows)-1)
	t.Top = t.clampedTop(t.pageSize())
	return t
}

func (t Table) SelectedRow() (Row, bool) {
	if t.Selected < 0 || t.Selected >= len(t.Rows) {
		return nil, false
	}
	return t.Rows[t.Selected], true
}

func (t Table) visibleRows() ([]Row, int) {
	page := t.pageSize()
	if page >= len(t.Rows) {
		return t.Rows, t.Selected
	}
	top := t.clampedTop(page)
	bottom := minInt(len(t.Rows), top+page)
	selected := -1
	if t.Selected >= top && t.Selected < bottom {
		selected = t.Selected - top
	}
	return t.Rows[top:bottom], selected
}

func (t Table) clampedTop(page int) int {
	if len(t.Rows) == 0 {
		return 0
	}
	maxTop := maxInt(0, len(t.Rows)-page)
	top := clampInt(t.Top, 0, maxTop)
	if t.Selected >= 0 {
		if t.Selected < top {
			top = t.Selected
		} else if t.Selected >= top+page {
			top = t.Selected - page + 1
		}
	}
	return clampInt(top, 0, maxTop)
}

func (t Table) pageSize() int {
	if t.Height <= 1 {
		return maxInt(1, len(t.Rows))
	}
	return maxInt(1, t.Height-1)
}
