// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type SimpleListItem struct {
	Label    string
	Detail   string
	Depth    int
	Header   bool
	Disabled bool
}

type SimpleList struct {
	Items    []SimpleListItem
	Selected int
	Width    int
	Height   int
	Empty    string
}

func (s SimpleList) View() string {
	if len(s.Items) == 0 {
		empty := s.Empty
		if empty == "" {
			empty = "no items"
		}
		return Muted(empty)
	}
	items := make([]list.Item, 0, len(s.Items))
	for _, item := range s.Items {
		items = append(items, simpleListEntry{item: item})
	}
	model := list.New(items, simpleListDelegate{}, maxInt(1, s.Width), maxInt(1, s.Height))
	model.SetShowTitle(false)
	model.SetShowStatusBar(false)
	model.SetFilteringEnabled(false)
	model.SetShowPagination(false)
	model.SetShowHelp(false)
	model.DisableQuitKeybindings()
	model.Select(clampInt(s.Selected, 0, len(items)-1))
	return strings.TrimRight(model.View(), "\n")
}

type simpleListEntry struct {
	item SimpleListItem
}

func (e simpleListEntry) FilterValue() string {
	return strings.TrimSpace(e.item.Label + " " + e.item.Detail)
}

type simpleListDelegate struct{}

func (simpleListDelegate) Height() int { return 1 }

func (simpleListDelegate) Spacing() int { return 0 }

func (simpleListDelegate) Update(_ tea.Msg, _ *list.Model) tea.Cmd { return nil }

func (simpleListDelegate) Render(w io.Writer, model list.Model, index int, listItem list.Item) {
	entry, ok := listItem.(simpleListEntry)
	if !ok {
		return
	}
	item := entry.item
	selected := index == model.Index()
	prefix := "  "
	if selected {
		prefix = Accent("› ")
	}
	label := strings.Repeat("  ", maxInt(0, item.Depth)) + item.Label
	switch {
	case item.Disabled:
		label = Muted(label)
	case item.Header:
		label = PanelTitle(label)
	case selected:
		label = Selected(label)
	default:
		label = Plain(label)
	}
	line := prefix + label
	if item.Detail != "" {
		gap := maxInt(1, model.Width()-lipgloss.Width(prefix+label)-lipgloss.Width(item.Detail)-1)
		line += strings.Repeat(" ", gap) + Muted(item.Detail)
	}
	_, _ = fmt.Fprint(w, Truncate(line, model.Width()))
}
