// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type PaletteCmd struct {
	ID    string
	Label string
	Hint  string
}

type Palette struct {
	input  textinput.Model
	cmds   []PaletteCmd
	cursor int
	opened bool
	picked *PaletteCmd
}

func newPalette(commands []PaletteCmd) Palette {
	input := NewTextInput("Search commands…", "❯ ")
	input.CharLimit = 64
	return Palette{input: input, cmds: append([]PaletteCmd{}, commands...)}
}

func (p *Palette) Open() {
	p.opened = true
	p.picked = nil
	p.cursor = 0
	p.input.SetValue("")
	p.input.Focus()
}

func (p *Palette) Close() {
	p.opened = false
	p.input.Blur()
}

func (p Palette) IsOpen() bool { return p.opened }

func (p *Palette) Picked() *PaletteCmd {
	pick := p.picked
	p.picked = nil
	return pick
}

func (p Palette) Update(msg tea.Msg) (Palette, tea.Cmd) {
	if !p.opened {
		return p, nil
	}
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			p.Close()
			return p, nil
		case "up", "ctrl+p":
			matches := p.filter()
			if len(matches) > 0 {
				p.cursor = (p.cursor - 1 + len(matches)) % len(matches)
			}
			return p, nil
		case "down", "ctrl+n":
			matches := p.filter()
			if len(matches) > 0 {
				p.cursor = (p.cursor + 1) % len(matches)
			}
			return p, nil
		case "enter":
			matches := p.filter()
			if len(matches) > 0 && p.cursor < len(matches) {
				picked := matches[p.cursor]
				p.picked = &picked
				p.Close()
			}
			return p, nil
		}
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	if p.cursor >= len(p.filter()) {
		p.cursor = 0
	}
	return p, cmd
}

func (p Palette) Card() string {
	if !p.opened {
		return ""
	}
	matches := p.filter()
	const width = 60
	var body strings.Builder
	body.WriteString(styles.OverlayTitle.Render("Command Palette"))
	body.WriteString("\n")
	body.WriteString(TextInputView(p.input))
	body.WriteString("\n\n")
	maxRows := 10
	if len(matches) == 0 {
		body.WriteString(styles.Mute.Render("no matches"))
	}
	for i, cmd := range matches {
		if i >= maxRows {
			body.WriteString(styles.Mute.Render("…") + "\n")
			break
		}
		line := padTo(cmd.Label, width-16) + styles.Mute.Render(cmd.Hint)
		if i == p.cursor {
			line = styles.Selected.Render("› " + padTo(cmd.Label, width-16) + styles.Mute.Render(cmd.Hint))
		} else {
			line = "  " + line
		}
		body.WriteString(line)
		body.WriteString("\n")
	}
	body.WriteString("\n")
	body.WriteString(styles.Mute.Render("↑↓ select · ⏎ run · Esc close"))
	return styles.Overlay.Width(width).Render(body.String())
}

func (p Palette) filter() []PaletteCmd {
	query := strings.ToLower(strings.TrimSpace(p.input.Value()))
	if query == "" {
		return p.cmds
	}
	var out []PaletteCmd
	for _, cmd := range p.cmds {
		if strings.Contains(strings.ToLower(cmd.Label), query) || strings.Contains(strings.ToLower(cmd.ID), query) {
			out = append(out, cmd)
		}
	}
	return out
}
