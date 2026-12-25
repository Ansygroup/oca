// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

type Help struct {
	opened bool
}

func (h *Help) Open() { h.opened = true }

func (h *Help) Close() { h.opened = false }

func (h Help) IsOpen() bool { return h.opened }

func (h Help) Card() string {
	if !h.opened {
		return ""
	}
	sections := []helpSection{
		{"Global", []KeyHint{
			Hint("1..6", "Jump to tab by index"),
			Hint("Tab / S-Tab", "Cycle tabs"),
			Hint("Ctrl+K", "Command palette"),
			Hint("?", "This help"),
			Hint("Esc", "Close overlay / back"),
			Hint("/", "Focus filter / search"),
			Hint("q", "Quit"),
		}},
		{"Tasks", []KeyHint{
			Hint("n", "New task"),
			Hint("↑/↓ j/k", "Select task"),
			Hint("Enter", "Fullscreen task session view"),
			Hint("a", "Abort (→ task.canceled, exit 130)"),
			Hint("x", "Kill (→ task.failed, exit 1)"),
			Hint("t", "Force timeout (→ task.timeout, exit 124)"),
		}},
		{"Sandboxes", []KeyHint{
			Hint("n", "New sandbox"),
			Hint("d", "Destroy sandbox"),
			Hint("i", "Inspect detail"),
			Hint("r", "Reprovision sandbox"),
			Hint("c", "Clone sandbox"),
		}},
		{"VMs", []KeyHint{
			Hint("a", "Add VM target"),
			Hint("l", "List/refresh VMs"),
			Hint("t", "Test connection"),
			Hint("r", "Remove from registry"),
			Hint("d", "Down/destroy selected VM"),
			Hint("w", "Open VM dashboard"),
		}},
		{"Link editor (in Sandboxes tab)", []KeyHint{
			Hint("Tab / b", "Enter link slots for selected sandbox"),
			Hint("S-Tab", "previous column"),
			Hint("↑ ↓ j k", "navigate within column"),
			Hint("b / Enter", "Link selected VM to selected slot"),
			Hint("u", "Unlink selected slot"),
			Hint("a", "Auto-link best eligible VM"),
			Hint("r", "Replace selected slot with selected VM"),
			Hint("Esc", "cancel pending replace / step left"),
			Hint("i", "VM info toast"),
		}},
		{"Inference", []KeyHint{
			Hint("Tab", "Switch focus between quadrants"),
			Hint("n / e / ⌫", "New / edit / remove (route or provider)"),
			Hint("t", "Test route"),
		}},
		{"Logs", []KeyHint{
			Hint("f", "Toggle follow"),
			Hint("s / l", "Cycle source / level filter"),
			Hint("/", "Focus search"),
			Hint("c", "Clear visible"),
			Hint("j", "Toggle JSON view"),
		}},
		{"Settings", []KeyHint{
			Hint("↑↓", "Move in sub-nav"),
			Hint("Enter", "Focus sub-view body"),
			Hint("Esc", "Return focus to sub-nav"),
		}},
	}
	const width = 76
	var b strings.Builder
	b.WriteString(styles.OverlayTitle.Render("Keybindings"))
	b.WriteString("\n")
	for _, section := range sections {
		b.WriteString(styles.PanelTitle.Render(section.Title))
		b.WriteString("\n")
		for _, hint := range section.Hints {
			line := "  " + styles.KeyHint.Render(padTo(hint.Key, 14)) + " " + styles.KeyDesc.Render(hint.Desc)
			b.WriteString(line)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(styles.Mute.Render("Esc to close"))
	return styles.Overlay.Width(width).Render(b.String())
}

type helpSection struct {
	Title string
	Hints []KeyHint
}
