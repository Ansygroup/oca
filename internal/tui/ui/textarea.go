// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

type TextArea struct {
	Title       string
	Width       int
	Height      int
	model       textarea.Model
	submitted   bool
	canceled    bool
	placeholder string
}

func NewTextArea(title, placeholder string, width, height int) TextArea {
	model := textarea.New()
	model.Placeholder = placeholder
	model.Prompt = "› "
	model.FocusedStyle.Text = styles.Text
	model.FocusedStyle.Prompt = styles.InputPrompt
	model.FocusedStyle.Placeholder = styles.Mute
	model.BlurredStyle.Text = styles.Text
	model.BlurredStyle.Prompt = styles.Mute
	model.BlurredStyle.Placeholder = styles.Mute
	model.SetWidth(maxInt(1, width))
	model.SetHeight(maxInt(1, height))
	_ = model.Focus()
	return TextArea{
		Title:       title,
		Width:       width,
		Height:      height,
		model:       model,
		placeholder: placeholder,
	}
}

func (a TextArea) Init() tea.Cmd { return textarea.Blink }

func (a TextArea) Update(msg tea.Msg) (TextArea, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "esc":
			a.canceled = true
			return a, nil
		case "ctrl+s":
			a.submitted = true
			return a, nil
		}
	}
	var cmd tea.Cmd
	a.model, cmd = a.model.Update(msg)
	return a, cmd
}

func (a TextArea) View() string {
	model := a.model
	width := maxInt(1, a.Width)
	height := maxInt(1, a.Height)
	model.SetWidth(width)
	model.SetHeight(height)

	var b strings.Builder
	if a.Title != "" {
		b.WriteString(styles.Title.Render(a.Title))
		b.WriteString("\n")
	}
	b.WriteString(model.View())
	b.WriteString("\n")
	b.WriteString(styles.Mute.Render("Esc cancel · Ctrl+S submit"))
	return b.String()
}

func (a TextArea) Value() string { return a.model.Value() }

func (a *TextArea) SetValue(value string) { a.model.SetValue(value) }

func (a TextArea) Submitted() bool { return a.submitted }

func (a TextArea) Canceled() bool { return a.canceled }

func (a *TextArea) ResetSubmitted() { a.submitted = false }
