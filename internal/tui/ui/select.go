// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import tea "github.com/charmbracelet/bubbletea"

type Option struct {
	ID       string
	Label    string
	Detail   string
	Disabled bool
}

type SelectList struct {
	Options  []Option
	Selected int
	Top      int
	Width    int
	Height   int
	Wrap     bool
	Empty    string
}

type SelectAction struct {
	Moved    bool
	Selected bool
	Option   Option
	Index    int
}

func (s SelectList) View() string {
	rows := make([]Row, 0, len(s.Options))
	labelW, detailW := s.columnWidths()
	for i, option := range s.Options {
		marker := "( ) "
		if i == s.Selected {
			marker = "(*) "
		}
		label := marker + option.Label
		detail := option.Detail
		if option.Disabled {
			label = styles.Mute.Render(label)
			detail = styles.Mute.Render(detail)
		}
		rows = append(rows, Row{label, detail})
	}
	return Table{
		Columns: []Column{{Title: "option", Width: labelW}, {Title: "detail", Width: detailW}},
		Rows:    rows, Selected: s.Selected, Top: s.Top, Height: s.Height,
		Cursor: true, Wrap: s.Wrap, Empty: firstNonEmpty(s.Empty, "no options"),
	}.View()
}

func (s SelectList) Update(msg tea.Msg) (SelectList, SelectAction) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return s, SelectAction{}
	}
	switch km.String() {
	case "up", "k":
		s = s.move(-1)
		return s, SelectAction{Moved: true}
	case "down", "j":
		s = s.move(1)
		return s, SelectAction{Moved: true}
	case "pgup":
		s = s.move(-listPageSize(len(s.Options), s.Height))
		return s, SelectAction{Moved: true}
	case "pgdown":
		s = s.move(listPageSize(len(s.Options), s.Height))
		return s, SelectAction{Moved: true}
	case "home":
		s.Selected = 0
		s.Top = tableTop(len(s.Options), s.Selected, s.Top, s.Height)
		return s, SelectAction{Moved: true}
	case "end":
		s.Selected = maxInt(0, len(s.Options)-1)
		s.Top = tableTop(len(s.Options), s.Selected, s.Top, s.Height)
		return s, SelectAction{Moved: true}
	case "enter", " ", "space":
		option, ok := s.SelectedOption()
		if !ok || option.Disabled {
			return s, SelectAction{Option: option, Index: s.Selected}
		}
		return s, SelectAction{Selected: true, Option: option, Index: s.Selected}
	default:
		return s, SelectAction{}
	}
}

func (s SelectList) SelectedOption() (Option, bool) {
	if s.Selected < 0 || s.Selected >= len(s.Options) {
		return Option{}, false
	}
	return s.Options[s.Selected], true
}

func (s SelectList) move(delta int) SelectList {
	if len(s.Options) == 0 {
		s.Selected = 0
		s.Top = 0
		return s
	}
	next := s.Selected + delta
	if s.Selected < 0 {
		next = 0
	}
	if s.Wrap {
		next = (next%len(s.Options) + len(s.Options)) % len(s.Options)
	}
	s.Selected = clampInt(next, 0, len(s.Options)-1)
	s.Top = tableTop(len(s.Options), s.Selected, s.Top, s.Height)
	return s
}

func (s SelectList) columnWidths() (int, int) {
	labelW, detailW := 24, 30
	if s.Width > 0 {
		inner := maxInt(16, s.Width-4)
		labelW = minInt(28, maxInt(12, inner/2))
		detailW = maxInt(8, inner-labelW-1)
	}
	return labelW, detailW
}
