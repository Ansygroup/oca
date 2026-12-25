// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type Field struct {
	Label       string
	Key         string
	Placeholder string
	Initial     string
	Required    bool
	Sensitive   bool
	Options     []string
}

type Form struct {
	title     string
	fields    []Field
	inputs    []textinput.Model
	focus     int
	submitted bool
	canceled  bool
	err       string
}

func newForm(title string, fields []Field) Form {
	inputs := make([]textinput.Model, len(fields))
	for i, field := range fields {
		input := NewTextInput(field.Placeholder, "› ")
		input.TextStyle = styles.Text
		input.CharLimit = 128
		if field.Initial != "" {
			input.SetValue(field.Initial)
		} else if len(field.Options) > 0 {
			input.SetValue(field.Options[0])
		}
		if field.Sensitive {
			input.EchoMode = textinput.EchoPassword
			input.EchoCharacter = '*'
		}
		if i == 0 {
			input.Focus()
		}
		inputs[i] = input
	}
	return Form{title: title, fields: fields, inputs: inputs}
}

func (f Form) Init() tea.Cmd { return textinput.Blink }

func (f Form) Update(msg tea.Msg) (Form, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			f.canceled = true
			return f, nil
		case "tab", "down":
			f.focusNext()
			return f, nil
		case "shift+tab", "up":
			f.focusPrev()
			return f, nil
		case "enter":
			if f.focus == len(f.fields)-1 {
				return f.submit(), nil
			}
			f.focusNext()
			return f, nil
		case "ctrl+s":
			return f.submit(), nil
		case "left":
			if f.cycleOption(-1) {
				return f, nil
			}
		case "right":
			if f.cycleOption(1) {
				return f, nil
			}
		}
	}
	var cmd tea.Cmd
	f.inputs[f.focus], cmd = f.inputs[f.focus].Update(msg)
	return f, cmd
}

func (f *Form) focusNext() {
	f.inputs[f.focus].Blur()
	f.focus = (f.focus + 1) % len(f.inputs)
	f.inputs[f.focus].Focus()
}

func (f *Form) focusPrev() {
	f.inputs[f.focus].Blur()
	f.focus = (f.focus - 1 + len(f.inputs)) % len(f.inputs)
	f.inputs[f.focus].Focus()
}

func (f Form) View(width int) string {
	var b strings.Builder
	b.WriteString(styles.OverlayTitle.Render(f.title))
	b.WriteString("\n")
	b.WriteString(f.FieldsView(width))
	b.WriteString(f.FooterView())
	return Wrap(b.String(), width)
}

func (f Form) FieldsView(width int, keys ...string) string {
	keySet := map[string]bool{}
	for _, key := range keys {
		keySet[key] = true
	}
	var b strings.Builder
	for i, field := range f.fields {
		if len(keySet) > 0 && !keySet[field.Key] {
			continue
		}
		label := field.Label
		if field.Required {
			label += styles.StatusErr.Render(" *")
		}
		b.WriteString(styles.Title.Render(label))
		b.WriteString("\n")
		input := f.inputs[i]
		input.Width = maxInt(1, width-4)
		b.WriteString(TextInputView(input))
		b.WriteString("\n")
		if len(field.Options) > 0 {
			b.WriteString(styles.Mute.Render("  ←/→ choose · valid: " + strings.Join(field.Options, ", ")))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func (f Form) FooterView() string {
	var b strings.Builder
	b.WriteString(styles.Mute.Render("Tab/Shift+Tab move · Enter advance · Esc cancel · Ctrl+S submit"))
	if f.err != "" {
		b.WriteString("\n")
		b.WriteString(styles.StatusErr.Render(f.err))
	}
	return b.String()
}

func (f Form) Values() map[string]string {
	values := make(map[string]string, len(f.fields))
	for i, field := range f.fields {
		values[field.Key] = f.inputs[i].Value()
	}
	return values
}

func (f *Form) refreshFields(fields []Field) {
	if len(fields) != len(f.fields) {
		return
	}
	for i := range fields {
		if fields[i].Key != f.fields[i].Key {
			return
		}
	}
	for i, field := range fields {
		current := f.inputs[i].Value()
		oldDefault := fieldDefaultValue(f.fields[i])
		newDefault := fieldDefaultValue(field)
		f.fields[i] = field
		f.inputs[i].Placeholder = field.Placeholder
		if current == oldDefault && newDefault != oldDefault {
			f.inputs[i].SetValue(newDefault)
		}
	}
}

func fieldDefaultValue(field Field) string {
	if field.Initial != "" {
		return field.Initial
	}
	if len(field.Options) > 0 {
		return field.Options[0]
	}
	return ""
}

func (f Form) Submitted() bool { return f.submitted }

func (f Form) Canceled() bool { return f.canceled }

func (f *Form) ResetSubmitted() { f.submitted = false }

func (f Form) Error() string { return f.err }

func (f Form) submit() Form {
	for i, field := range f.fields {
		value := strings.TrimSpace(f.inputs[i].Value())
		if field.Required && value == "" {
			f.focusField(i)
			f.err = field.Label + " is required"
			f.submitted = false
			return f
		}
		if len(field.Options) > 0 && value != "" && !containsOption(field.Options, value) {
			f.focusField(i)
			f.err = field.Label + " must be one of: " + strings.Join(field.Options, ", ")
			f.submitted = false
			return f
		}
	}
	f.err = ""
	f.submitted = true
	return f
}

func (f *Form) focusField(idx int) {
	if idx < 0 || idx >= len(f.inputs) {
		return
	}
	f.inputs[f.focus].Blur()
	f.focus = idx
	f.inputs[f.focus].Focus()
}

func (f *Form) cycleOption(delta int) bool {
	if f.focus < 0 || f.focus >= len(f.fields) {
		return false
	}
	options := f.fields[f.focus].Options
	if len(options) == 0 {
		return false
	}
	current := strings.TrimSpace(f.inputs[f.focus].Value())
	idx := 0
	for i, option := range options {
		if option == current {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(options)) % len(options)
	f.inputs[f.focus].SetValue(options[idx])
	f.err = ""
	return true
}

func containsOption(options []string, value string) bool {
	for _, option := range options {
		if option == value {
			return true
		}
	}
	return false
}
