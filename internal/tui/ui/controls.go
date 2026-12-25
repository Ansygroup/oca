// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
)

func NewTextInput(placeholder, prompt string) textinput.Model {
	model := textinput.New()
	model.Placeholder = placeholder
	model.Prompt = prompt
	model.PromptStyle = styles.InputPrompt
	return model
}

func TextInputView(model textinput.Model) string { return model.View() }

func ViewportView(model viewport.Model) string { return model.View() }

func ScrollableText(content string, width, height int, followBottom bool) string {
	model := viewport.New(maxInt(1, width), maxInt(1, height))
	model.SetHorizontalStep(8)
	model.SetContent(strings.TrimRight(content, "\n"))
	if followBottom {
		model.GotoBottom()
	}
	return model.View()
}

func FormView(form Form, width int) string { return form.View(width) }

func Button(label string, focused bool) string {
	if focused {
		return styles.Selected.Render(" " + label + " ")
	}
	return styles.Mute.Render("[ " + label + " ]")
}

func Toggle(label string, on, focused, disabled bool) string {
	token := "[ ]"
	if on {
		token = "[x]"
	}
	text := token + " " + label
	if disabled {
		return styles.Mute.Render(text)
	}
	if focused {
		return styles.Selected.Render(text)
	}
	return styles.Text.Render(text)
}
