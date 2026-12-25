// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// WizardStep describes one step of a Wizard. Fields are rendered via a Form.
// Optional hooks add branching (Next), skipping (Visible), runtime-computed
// fields (DynamicFields), blocking validation (Validate) and a non-blocking
// annotation line (Note).
type WizardStep struct {
	ID            string
	Title         string
	Fields        []Field
	DynamicFields func(values map[string]string) []Field
	Validate      func(values map[string]string) error
	Note          func(values map[string]string) (string, Tone)
	Next          func(values map[string]string) string
	Visible       func(values map[string]string) bool
}

// Wizard is a multi-step form flow built on top of Form.
type Wizard struct {
	title     string
	steps     []WizardStep
	values    map[string]string
	history   []int
	current   int
	form      Form
	hasForm   bool
	completed bool
	canceled  bool
	err       string
}

func NewWizard(title string, steps []WizardStep) Wizard {
	w := Wizard{title: title, steps: steps, values: map[string]string{}}
	w.current = w.skipInvisible(0)
	if w.current < 0 {
		w.current = 0
	}
	w.enterStep(w.current)
	return w
}

func (w Wizard) Init() tea.Cmd {
	if w.hasForm {
		return w.form.Init()
	}
	return nil
}

func (w *Wizard) enterStep(idx int) {
	step := w.steps[idx]
	fields := step.Fields
	if step.DynamicFields != nil {
		fields = step.DynamicFields(w.values)
	}
	seeded := make([]Field, len(fields))
	copy(seeded, fields)
	for i := range seeded {
		if v, ok := w.values[seeded[i].Key]; ok && v != "" {
			seeded[i].Initial = v
		}
	}
	if len(seeded) > 0 {
		w.form = NewForm(step.Title, seeded)
		w.hasForm = true
	} else {
		w.form = Form{}
		w.hasForm = false
	}
}

func (w Wizard) Update(msg tea.Msg) (Wizard, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "ctrl+b":
			return w.back(), nil
		}
		if !w.hasForm {
			switch km.String() {
			case "esc":
				return w.cancelOrBack(), nil
			case "enter", "ctrl+s", "ctrl+n":
				return w.advance(), nil
			}
			return w, nil
		}
	}
	if !w.hasForm {
		return w, nil
	}
	var cmd tea.Cmd
	w.form, cmd = w.form.Update(msg)
	if w.form.Canceled() {
		return w.cancelOrBack(), cmd
	}
	if w.form.Submitted() {
		return w.advance(), cmd
	}
	w.refreshDynamicFields()
	return w, cmd
}

func (w *Wizard) refreshDynamicFields() {
	step := w.steps[w.current]
	if step.DynamicFields == nil {
		return
	}
	w.form.refreshFields(step.DynamicFields(w.mergedValues()))
}

func (w Wizard) cancelOrBack() Wizard {
	if len(w.history) == 0 {
		w.canceled = true
		return w
	}
	return w.back()
}

func (w Wizard) back() Wizard {
	w.values = w.mergedValues()
	if len(w.history) == 0 {
		w.err = ""
		w.enterStep(w.current)
		return w
	}
	prev := w.history[len(w.history)-1]
	w.history = w.history[:len(w.history)-1]
	w.current = prev
	w.err = ""
	w.enterStep(prev)
	return w
}

func (w Wizard) advance() Wizard {
	merged := w.mergedValues()
	step := w.steps[w.current]
	if step.Validate != nil {
		if err := step.Validate(merged); err != nil {
			w.err = err.Error()
			if w.hasForm {
				w.form.ResetSubmitted()
			}
			return w
		}
	}
	w.values = merged
	w.err = ""
	next := w.nextIndex()
	if next < 0 {
		w.completed = true
		return w
	}
	w.history = append(w.history, w.current)
	w.current = next
	w.enterStep(next)
	return w
}

func (w Wizard) mergedValues() map[string]string {
	out := make(map[string]string, len(w.values)+4)
	for k, v := range w.values {
		out[k] = v
	}
	if w.hasForm {
		for k, v := range w.form.Values() {
			out[k] = v
		}
	}
	return out
}

func (w Wizard) nextIndex() int {
	step := w.steps[w.current]
	if step.Next != nil {
		if id := step.Next(w.values); id != "" {
			for i, s := range w.steps {
				if s.ID == id {
					return w.skipInvisible(i)
				}
			}
		}
	}
	return w.skipInvisible(w.current + 1)
}

func (w Wizard) skipInvisible(i int) int {
	for ; i < len(w.steps); i++ {
		s := w.steps[i]
		if s.Visible == nil || s.Visible(w.values) {
			return i
		}
	}
	return -1
}

func (w Wizard) Values() map[string]string { return w.mergedValues() }
func (w Wizard) Completed() bool           { return w.completed }
func (w Wizard) Canceled() bool            { return w.canceled }

func (w Wizard) progress() string {
	return fmt.Sprintf("Step %d · %s", len(w.history)+1, w.steps[w.current].Title)
}

func (w Wizard) View(width int) string {
	var b strings.Builder
	b.WriteString(styles.OverlayTitle.Render(w.title))
	b.WriteString("\n")
	b.WriteString(styles.Mute.Render(w.progress()))
	b.WriteString("\n")
	merged := w.mergedValues()
	if w.hasForm {
		b.WriteString(w.form.FieldsView(width))
	}
	if note := w.steps[w.current].Note; note != nil {
		if text, tone := note(merged); text != "" {
			b.WriteString(Text(text, tone))
			b.WriteString("\n")
		}
	}
	b.WriteString(styles.Mute.Render("Enter/Ctrl+N next · Ctrl+B back · Esc back/cancel · Ctrl+S finish"))
	if w.err != "" {
		b.WriteString("\n")
		b.WriteString(styles.StatusErr.Render(w.err))
	}
	return Wrap(b.String(), width)
}
