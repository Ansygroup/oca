// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import tea "github.com/charmbracelet/bubbletea"

const (
	defaultModalWizardWidth = 76
	defaultModalWizardInset = 4
)

// ModalWizard wraps a Wizard with the shared modal-card presentation.
type ModalWizard struct {
	Wizard       Wizard
	Width        int
	ContentWidth int
}

type ModalWizardOption func(*ModalWizard)

func NewModalWizard(w Wizard, opts ...ModalWizardOption) ModalWizard {
	m := ModalWizard{
		Wizard:       w,
		Width:        defaultModalWizardWidth,
		ContentWidth: defaultModalWizardWidth - defaultModalWizardInset,
	}
	for _, opt := range opts {
		opt(&m)
	}
	m.Width = maxInt(1, m.Width)
	if m.ContentWidth <= 0 || m.ContentWidth >= m.Width {
		m.ContentWidth = maxInt(1, m.Width-defaultModalWizardInset)
	}
	return m
}

func WithModalWizardWidth(width int) ModalWizardOption {
	return func(m *ModalWizard) {
		m.Width = width
		m.ContentWidth = width - defaultModalWizardInset
	}
}

func (m ModalWizard) Init() tea.Cmd { return m.Wizard.Init() }

func (m ModalWizard) Update(msg tea.Msg) (ModalWizard, tea.Cmd) {
	wiz, cmd := m.Wizard.Update(msg)
	m.Wizard = wiz
	return m, cmd
}

func (m ModalWizard) Card() string {
	return Overlay(m.Width, m.Wizard.View(m.ContentWidth))
}

func (m ModalWizard) Completed() bool           { return m.Wizard.Completed() }
func (m ModalWizard) Canceled() bool            { return m.Wizard.Canceled() }
func (m ModalWizard) Values() map[string]string { return m.Wizard.Values() }
