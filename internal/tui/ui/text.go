// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type Tone int

const (
	ToneText Tone = iota
	ToneMuted
	ToneDim
	ToneAccent
	ToneSuccess
	ToneWarning
	ToneDanger
	ToneInfo
	ToneStatusMuted
	ToneTitle
	TonePanelTitle
	ToneSelected
	ToneRowHighlight
)

func Text(value string, tone Tone) string {
	switch tone {
	case ToneMuted:
		return styles.Mute.Render(value)
	case ToneDim:
		return styles.Dim.Render(value)
	case ToneAccent:
		return styles.Accent.Render(value)
	case ToneSuccess:
		return styles.StatusOk.Render(value)
	case ToneWarning:
		return styles.StatusWarn.Render(value)
	case ToneDanger:
		return styles.StatusErr.Render(value)
	case ToneInfo:
		return styles.StatusInfo.Render(value)
	case ToneStatusMuted:
		return styles.StatusMute.Render(value)
	case ToneTitle:
		return styles.Title.Render(value)
	case TonePanelTitle:
		return styles.PanelTitle.Render(value)
	case ToneSelected:
		return styles.Selected.Render(value)
	case ToneRowHighlight:
		return styles.RowHighlight.Render(value)
	default:
		return styles.Text.Render(value)
	}
}

func Plain(value string) string { return Text(value, ToneText) }

func Muted(value string) string { return Text(value, ToneMuted) }

func Dim(value string) string { return Text(value, ToneDim) }

func Accent(value string) string { return Text(value, ToneAccent) }

func Success(value string) string { return Text(value, ToneSuccess) }

func Warning(value string) string { return Text(value, ToneWarning) }

func Danger(value string) string { return Text(value, ToneDanger) }

func Info(value string) string { return Text(value, ToneInfo) }

func StatusMuted(value string) string { return Text(value, ToneStatusMuted) }

func Link(label, url string) string {
	label = strings.TrimSpace(label)
	url = strings.TrimSpace(url)
	if label == "" {
		label = url
	}
	if url == "" {
		return label
	}
	replacer := strings.NewReplacer("\x1b", "", "\x07", "")
	label = replacer.Replace(label)
	url = replacer.Replace(url)
	return "\x1b]8;;" + url + "\x1b\\" + label + "\x1b]8;;\x1b\\"
}

func Title(value string) string { return Text(value, ToneTitle) }

func PanelTitle(value string) string { return Text(value, TonePanelTitle) }

func Selected(value string) string { return Text(value, ToneSelected) }

func Highlight(value string) string { return Text(value, ToneRowHighlight) }

func Select(value string, selected bool) string {
	if selected {
		return Selected(value)
	}
	return Plain(value)
}

func LabelValue(label, value string, width int) string {
	if width < 1 {
		width = 1
	}
	return styles.Mute.Render(Pad(label, width)) + " " + styles.Text.Render(value)
}

func Separator(width int) string { return styles.Separator(maxInt(1, width)) }

func Pad(value string, width int) string { return styles.Pad(value, width) }

func PadLeft(value string, width int) string {
	if width <= 0 {
		return ""
	}
	value = Truncate(value, width)
	if w := lipgloss.Width(value); w < width {
		value = strings.Repeat(" ", width-w) + value
	}
	return value
}

func Truncate(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	return lipgloss.NewStyle().MaxWidth(width).Render(value)
}

func Wrap(value string, width int) string {
	if width <= 0 {
		return ""
	}
	return lipgloss.NewStyle().Width(width).Render(value)
}
