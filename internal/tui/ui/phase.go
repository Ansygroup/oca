// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "strings"

type PhaseState int

const (
	PhasePending PhaseState = iota
	PhaseActive
	PhaseDone
)

type Phase struct {
	Label string
	State PhaseState
}

type PhaseBanner struct {
	Title  string
	Meta   string
	Phases []Phase
	Width  int
}

func (b PhaseBanner) View() string {
	parts := make([]string, 0, len(b.Phases))
	for _, phase := range b.Phases {
		parts = append(parts, renderPhase(phase))
	}
	body := Title(b.Title)
	if strings.TrimSpace(b.Meta) != "" {
		body += "\n" + b.Meta
	}
	if len(parts) > 0 {
		body += "\n" + strings.Join(parts, "  ─  ")
	}
	return Panel{Body: body, Width: b.Width}.View()
}

func renderPhase(phase Phase) string {
	glyph := "○"
	tone := ToneStatusMuted
	switch phase.State {
	case PhaseActive:
		glyph = "◐"
		tone = ToneWarning
	case PhaseDone:
		glyph = "●"
		tone = ToneSuccess
	}
	return Text(glyph+" "+phase.Label, tone)
}
