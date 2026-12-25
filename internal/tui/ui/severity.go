// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Severity is the presentation-level health classification for a status
// string. It is the single source of truth that maps any status the TUI
// surfaces to a glyph + style, replacing the per-call-site string matching
// that previously lived in status.go and header.go.
type Severity int

const (
	SeverityInfo Severity = iota // default for unrecognised status
	SeverityOk
	SeverityWarn
	SeverityErr
	SeverityMuted
	SeverityTimeout
	SeverityCanceled
)

type severityVisual struct {
	glyph string
	style lipgloss.Style
}

func (s Severity) visual() severityVisual {
	switch s {
	case SeverityOk:
		return severityVisual{"●", styles.StatusOk}
	case SeverityWarn:
		return severityVisual{"◐", styles.StatusWarn}
	case SeverityErr:
		return severityVisual{"✗", styles.StatusErr}
	case SeverityMuted:
		return severityVisual{"·", styles.StatusMute}
	case SeverityTimeout:
		return severityVisual{"⧗", styles.StatusTimeout}
	case SeverityCanceled:
		return severityVisual{"⊘", styles.StatusMute}
	default: // SeverityInfo
		return severityVisual{"·", styles.StatusInfo}
	}
}

// Glyph is the status icon for the severity.
func (s Severity) Glyph() string { return s.visual().glyph }

// Style is the lipgloss style for the severity.
func (s Severity) Style() lipgloss.Style { return s.visual().style }

// statusSeverity is the single keyword -> severity table. Keys are lowercase,
// trimmed, whole-string status values. Synonyms (fail/failed, 2xx/4xx/5xx) are
// listed explicitly; there is intentionally no substring matching.
var statusSeverity = map[string]Severity{
	"ok": SeverityOk, "ready": SeverityOk, "up": SeverityOk, "installed": SeverityOk,
	"done": SeverityOk, "completed": SeverityOk, "running": SeverityOk,
	"connected": SeverityOk, "healthy": SeverityOk, "2xx": SeverityOk,

	"warn": SeverityWarn, "provisioning": SeverityWarn, "pulling": SeverityWarn,
	"bootstrapping": SeverityWarn, "installing": SeverityWarn, "queued": SeverityWarn,
	"planning": SeverityWarn, "executing": SeverityWarn, "destroying": SeverityWarn,
	"removing": SeverityWarn, "testing": SeverityWarn, "degraded": SeverityWarn,
	"paused": SeverityWarn, "stopped": SeverityWarn, "loading": SeverityWarn,
	"pending": SeverityWarn, "starting": SeverityWarn, "4xx": SeverityWarn,

	"failed": SeverityErr, "fail": SeverityErr, "error": SeverityErr, "down": SeverityErr,
	"unavailable": SeverityErr, "status unavailable": SeverityErr,
	"missing": SeverityErr, "missing key": SeverityErr, "5xx": SeverityErr,

	"timeout":  SeverityTimeout,
	"canceled": SeverityCanceled,

	"not configured": SeverityMuted, "idle": SeverityMuted,
}

// Classify maps a status string to its Severity using exact, case-insensitive
// matching on the trimmed string. Unrecognised values fall back to
// SeverityInfo. No substring matching: "disconnected" does NOT match
// "connected".
func Classify(status string) Severity {
	if sev, ok := statusSeverity[strings.ToLower(strings.TrimSpace(status))]; ok {
		return sev
	}
	return SeverityInfo
}
