// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type Modal struct {
	Base       string
	Card       string
	Title      string
	Body       string
	Width      int
	Height     int
	CardWidth  int
	CardHeight int
	Scroll     int
}

type ModalAction struct {
	Moved  bool
	Closed bool
}

func (m Modal) View() string {
	card := m.Card
	if card == "" {
		card = m.card()
	}
	return Composite(DimText(m.Base), card, m.Width, m.Height)
}

func (m Modal) Update(msg tea.Msg) (Modal, ModalAction) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, ModalAction{}
	}
	switch km.String() {
	case "esc":
		return m, ModalAction{Closed: true}
	case "up", "k":
		m.Scroll = maxInt(0, m.Scroll-1)
		return m, ModalAction{Moved: true}
	case "down", "j":
		m.Scroll = m.clampScroll(m.Scroll + 1)
		return m, ModalAction{Moved: true}
	case "pgup":
		m.Scroll = maxInt(0, m.Scroll-m.bodyHeight())
		return m, ModalAction{Moved: true}
	case "pgdown":
		m.Scroll = m.clampScroll(m.Scroll + m.bodyHeight())
		return m, ModalAction{Moved: true}
	case "home":
		m.Scroll = 0
		return m, ModalAction{Moved: true}
	case "end":
		m.Scroll = m.clampScroll(len(linesOf(m.Body)))
		return m, ModalAction{Moved: true}
	default:
		return m, ModalAction{}
	}
}

func (m Modal) card() string {
	w := m.CardWidth
	if w <= 0 {
		w = clampInt((m.Width*3)/4, 24, maxInt(24, m.Width-4))
	}
	h := m.CardHeight
	if h <= 0 {
		h = clampInt((m.Height*3)/4, 6, maxInt(6, m.Height-2))
	}
	bodyLines := linesOf(m.Body)
	bodyH := maxInt(1, h-5)
	scroll := m.clampScroll(m.Scroll)
	end := minInt(len(bodyLines), scroll+bodyH)
	visible := ""
	if len(bodyLines) > 0 {
		visible = strings.Join(bodyLines[scroll:end], "\n")
	}
	footer := ""
	if len(bodyLines) > bodyH {
		footer = "up/down scroll · Esc close"
	}
	return Panel{Title: m.Title, Body: visible, Footer: footer, Width: w, Height: h, Focused: true}.View()
}

func (m Modal) bodyHeight() int {
	h := m.CardHeight
	if h <= 0 {
		h = clampInt((m.Height*3)/4, 6, maxInt(6, m.Height-2))
	}
	return maxInt(1, h-5)
}

func (m Modal) clampScroll(value int) int {
	maxScroll := maxInt(0, len(linesOf(m.Body))-m.bodyHeight())
	return clampInt(value, 0, maxScroll)
}

type Confirm struct {
	Title        string
	Message      string
	ConfirmLabel string
	CancelLabel  string
	FocusConfirm bool
	Width        int
}

type ConfirmAction struct {
	Confirmed bool
	Canceled  bool
}

func (c Confirm) View() string {
	confirm := firstNonEmpty(c.ConfirmLabel, "Confirm")
	cancel := firstNonEmpty(c.CancelLabel, "Cancel")
	body := strings.TrimSpace(c.Message)
	if body != "" {
		body += "\n\n"
	}
	body += Button(confirm, c.FocusConfirm) + "  " + Button(cancel, !c.FocusConfirm)
	return Panel{Title: c.Title, Body: body, Width: maxInt(28, c.Width), Focused: true}.View()
}

func (c Confirm) Update(msg tea.Msg) (Confirm, ConfirmAction) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return c, ConfirmAction{}
	}
	switch km.String() {
	case "left", "right", "h", "l", "tab", "shift+tab":
		c.FocusConfirm = !c.FocusConfirm
		return c, ConfirmAction{}
	case "y":
		return c, ConfirmAction{Confirmed: true}
	case "n", "esc":
		return c, ConfirmAction{Canceled: true}
	case "enter", " ", "space":
		if c.FocusConfirm {
			return c, ConfirmAction{Confirmed: true}
		}
		return c, ConfirmAction{Canceled: true}
	default:
		return c, ConfirmAction{}
	}
}
