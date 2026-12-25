// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import tea "github.com/charmbracelet/bubbletea"

type CheckboxState int

const (
	Unchecked CheckboxState = iota
	Checked
	Indeterminate
)

type Checkbox struct {
	ID       string
	Label    string
	State    CheckboxState
	Detail   string
	Disabled bool
}

type CheckboxList struct {
	Items             []Checkbox
	Selected          int
	Top               int
	Width             int
	Height            int
	Wrap              bool
	RoleColumnWidth   int
	DetailColumnWidth int
	Empty             string
}

type CheckboxAction struct {
	Moved   bool
	Toggled bool
	Item    Checkbox
	Index   int
}

func (l CheckboxList) View() string {
	rows := make([]Row, 0, len(l.Items))
	for _, item := range l.Items {
		label := checkboxToken(item.State) + " " + item.Label
		detail := item.Detail
		if item.Disabled {
			label = styles.Mute.Render(label)
			detail = styles.Mute.Render(detail)
		}
		rows = append(rows, Row{label, detail})
	}
	roleW, detailW := l.columnWidths()
	return Table{
		Columns: []Column{{Title: "role", Width: roleW}, {Title: "detail", Width: detailW}},
		Rows:    rows, Selected: l.Selected, Top: l.Top, Height: l.Height,
		Cursor: true, Wrap: l.Wrap, Empty: firstNonEmpty(l.Empty, "no options"),
	}.View()
}

func (l CheckboxList) Update(msg tea.Msg) (CheckboxList, CheckboxAction) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return l, CheckboxAction{}
	}
	switch km.String() {
	case "up", "k":
		l = l.move(-1)
		return l, CheckboxAction{Moved: true}
	case "down", "j":
		l = l.move(1)
		return l, CheckboxAction{Moved: true}
	case "pgup":
		l = l.move(-listPageSize(len(l.Items), l.Height))
		return l, CheckboxAction{Moved: true}
	case "pgdown":
		l = l.move(listPageSize(len(l.Items), l.Height))
		return l, CheckboxAction{Moved: true}
	case "home":
		l.Selected = 0
		l.Top = tableTop(len(l.Items), l.Selected, l.Top, l.Height)
		return l, CheckboxAction{Moved: true}
	case "end":
		l.Selected = maxInt(0, len(l.Items)-1)
		l.Top = tableTop(len(l.Items), l.Selected, l.Top, l.Height)
		return l, CheckboxAction{Moved: true}
	case "enter", " ", "space":
		l, action := l.ToggleSelected()
		return l, action
	default:
		return l, CheckboxAction{}
	}
}

func (l CheckboxList) ToggleSelected() (CheckboxList, CheckboxAction) {
	if l.Selected < 0 || l.Selected >= len(l.Items) {
		return l, CheckboxAction{}
	}
	item := l.Items[l.Selected]
	if item.Disabled {
		return l, CheckboxAction{Item: item, Index: l.Selected}
	}
	switch item.State {
	case Checked:
		item.State = Unchecked
	default:
		item.State = Checked
	}
	l.Items[l.Selected] = item
	return l, CheckboxAction{Toggled: true, Item: item, Index: l.Selected}
}

func (l CheckboxList) SelectedItem() (Checkbox, bool) {
	if l.Selected < 0 || l.Selected >= len(l.Items) {
		return Checkbox{}, false
	}
	return l.Items[l.Selected], true
}

func (l CheckboxList) move(delta int) CheckboxList {
	if len(l.Items) == 0 {
		l.Selected = 0
		l.Top = 0
		return l
	}
	next := l.Selected + delta
	if l.Selected < 0 {
		next = 0
	}
	if l.Wrap {
		next = (next%len(l.Items) + len(l.Items)) % len(l.Items)
	}
	l.Selected = clampInt(next, 0, len(l.Items)-1)
	l.Top = tableTop(len(l.Items), l.Selected, l.Top, l.Height)
	return l
}

func (l CheckboxList) columnWidths() (int, int) {
	roleW := l.RoleColumnWidth
	if roleW <= 0 {
		roleW = 16
	}
	detailW := l.DetailColumnWidth
	if detailW <= 0 {
		detailW = 24
	}
	if l.Width > 0 {
		inner := maxInt(12, l.Width-4)
		if roleW+detailW+1 > inner {
			detailW = maxInt(8, inner-roleW-1)
		}
	}
	return roleW, detailW
}

func checkboxToken(state CheckboxState) string {
	switch state {
	case Checked:
		return "[✓]"
	case Indeterminate:
		return "[-]"
	default:
		return "[ ]"
	}
}
