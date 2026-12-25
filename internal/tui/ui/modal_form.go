// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import tea "github.com/charmbracelet/bubbletea"

const (
	defaultModalFormWidth = 76
	defaultModalFormInset = 4
)

// ModalForm wraps a Form with the shared modal-card presentation.
//
// The parent view is supplied at render time via View, so the form can be used
// from any TUI workflow without coupling it to a specific screen or app model.
type ModalForm struct {
	Form      Form
	Width     int
	FormWidth int
	Suffix    string
}

type ModalFormOption func(*ModalForm)

func NewModalForm(form Form, opts ...ModalFormOption) ModalForm {
	m := ModalForm{
		Form:      form,
		Width:     defaultModalFormWidth,
		FormWidth: defaultModalFormWidth - defaultModalFormInset,
	}
	for _, opt := range opts {
		opt(&m)
	}
	m.Width = maxInt(1, m.Width)
	if m.FormWidth <= 0 || m.FormWidth >= m.Width {
		m.FormWidth = maxInt(1, m.Width-defaultModalFormInset)
	}
	return m
}

func WithModalFormWidth(width int) ModalFormOption {
	return func(m *ModalForm) {
		m.Width = width
		m.FormWidth = width - defaultModalFormInset
	}
}

func WithModalFormContentWidth(width int) ModalFormOption {
	return func(m *ModalForm) {
		m.FormWidth = width
	}
}

func WithModalFormSuffix(suffix string) ModalFormOption {
	return func(m *ModalForm) {
		m.Suffix = suffix
	}
}

func (m ModalForm) Init() tea.Cmd { return m.Form.Init() }

func (m ModalForm) Update(msg tea.Msg) (ModalForm, tea.Cmd) {
	form, cmd := m.Form.Update(msg)
	m.Form = form
	return m, cmd
}

func (m ModalForm) Card() string {
	body := FormView(m.Form, m.FormWidth)
	if m.Suffix != "" {
		body += "\n\n" + m.Suffix
	}
	return Overlay(m.Width, body)
}

func (m ModalForm) View(base string, width, height int) string {
	return Modal{Base: base, Card: m.Card(), Width: width, Height: height}.View()
}

func (m ModalForm) Values() map[string]string { return m.Form.Values() }

func (m ModalForm) Submitted() bool { return m.Form.Submitted() }

func (m ModalForm) Canceled() bool { return m.Form.Canceled() }

func (m *ModalForm) ResetSubmitted() { m.Form.ResetSubmitted() }
