// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type Tab struct {
	ID       string
	Label    string
	Disabled bool
}

type Tabs struct {
	Items  []Tab
	Active int
}

func (t Tabs) View() string {
	parts := make([]string, 0, len(t.Items))
	for i, item := range t.Items {
		label := item.Label
		if label == "" {
			label = item.ID
		}
		switch {
		case item.Disabled:
			parts = append(parts, styles.Mute.Render(" "+label+" "))
		case i == t.Active:
			parts = append(parts, styles.Selected.Render(" "+label+" "))
		default:
			parts = append(parts, styles.Text.Render(" "+label+" "))
		}
	}
	return strings.Join(parts, " ")
}

func (t Tabs) Update(msg tea.Msg) Tabs {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return t
	}
	switch km.String() {
	case "left", "h", "shift+tab":
		return t.Move(-1)
	case "right", "l", "tab":
		return t.Move(1)
	default:
		return t
	}
}

func (t Tabs) Move(delta int) Tabs {
	if len(t.Items) == 0 {
		t.Active = 0
		return t
	}
	next := t.Active
	for i := 0; i < len(t.Items); i++ {
		next = (next + delta + len(t.Items)) % len(t.Items)
		if !t.Items[next].Disabled {
			t.Active = next
			return t
		}
	}
	return t
}
