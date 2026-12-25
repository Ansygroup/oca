// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "github.com/charmbracelet/lipgloss"

var (
	ColorPrimary  = lipgloss.Color("#76B900")
	ColorPrimaryD = lipgloss.Color("#5A8C00")
	ColorActiveBg = lipgloss.Color("#17220A")
	ColorSelectBg = lipgloss.Color("#3B5C00")
	ColorAccent   = lipgloss.Color("#00D1B2")
	ColorBg       = lipgloss.Color("#0B0E0B")
	ColorPanel    = lipgloss.Color("#11161A")
	ColorPanelHi  = lipgloss.Color("#1A2128")
	ColorText     = lipgloss.Color("#E5E7EB")
	ColorMute     = lipgloss.Color("#6B7280")
	ColorDim      = lipgloss.Color("#4B5563")
	ColorDanger   = lipgloss.Color("#EF4444")
	ColorWarn     = lipgloss.Color("#F59E0B")
	ColorInfo     = lipgloss.Color("#38BDF8")
	ColorBorder   = lipgloss.Color("#2A3340")
	ColorCursor   = lipgloss.Color("#A3E635")
	ColorTimeout  = lipgloss.Color("#FB923C")
)

type styleSet struct {
	Brand            lipgloss.Style
	Title            lipgloss.Style
	Subtitle         lipgloss.Style
	Mute             lipgloss.Style
	Dim              lipgloss.Style
	Text             lipgloss.Style
	Accent           lipgloss.Style
	Panel            lipgloss.Style
	PanelFocused     lipgloss.Style
	PanelTitle       lipgloss.Style
	TabActive        lipgloss.Style
	TabInactive      lipgloss.Style
	TabMnemonic      lipgloss.Style
	HeaderBar        lipgloss.Style
	FooterBar        lipgloss.Style
	Rule             lipgloss.Style
	Selected         lipgloss.Style
	RowHighlight     lipgloss.Style
	Cursor           lipgloss.Style
	StatusOk         lipgloss.Style
	StatusWarn       lipgloss.Style
	StatusErr        lipgloss.Style
	StatusInfo       lipgloss.Style
	StatusMute       lipgloss.Style
	StatusTimeout    lipgloss.Style
	KeyHint          lipgloss.Style
	KeyDesc          lipgloss.Style
	Overlay          lipgloss.Style
	OverlayTitle     lipgloss.Style
	TableHeader      lipgloss.Style
	TableRow         lipgloss.Style
	TableRowSelected lipgloss.Style
	InputPrompt      lipgloss.Style
}

var styles = styleSet{
	Brand: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true),
	Title: lipgloss.NewStyle().
		Foreground(ColorText).
		Bold(true),
	Subtitle: lipgloss.NewStyle().
		Foreground(ColorMute),
	Mute: lipgloss.NewStyle().
		Foreground(ColorMute),
	Dim: lipgloss.NewStyle().
		Foreground(ColorDim),
	Text: lipgloss.NewStyle().
		Foreground(ColorText),
	Accent: lipgloss.NewStyle().
		Foreground(ColorAccent),
	Panel: lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorBorder).
		Padding(0, 1),
	PanelFocused: lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorPrimary).
		Padding(0, 1),
	PanelTitle: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true).
		Padding(0, 1),
	TabActive: lipgloss.NewStyle().
		Foreground(ColorBg).
		Background(ColorPrimary).
		Bold(true).
		Padding(0, 1),
	TabInactive: lipgloss.NewStyle().
		Foreground(ColorText).
		Padding(0, 1),
	TabMnemonic: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true),
	HeaderBar: lipgloss.NewStyle().
		Foreground(ColorText),
	FooterBar: lipgloss.NewStyle().
		Foreground(ColorMute),
	Rule: lipgloss.NewStyle().
		Foreground(ColorBorder),
	Selected: lipgloss.NewStyle().
		Foreground(ColorBg).
		Background(ColorPrimary).
		Bold(true),
	RowHighlight: lipgloss.NewStyle().
		Foreground(ColorText).
		Background(ColorSelectBg).
		Bold(true),
	Cursor: lipgloss.NewStyle().
		Foreground(ColorCursor).
		Bold(true),
	StatusOk: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true),
	StatusWarn: lipgloss.NewStyle().
		Foreground(ColorWarn).
		Bold(true),
	StatusErr: lipgloss.NewStyle().
		Foreground(ColorDanger).
		Bold(true),
	StatusInfo: lipgloss.NewStyle().
		Foreground(ColorInfo),
	StatusMute: lipgloss.NewStyle().
		Foreground(ColorMute),
	StatusTimeout: lipgloss.NewStyle().
		Foreground(ColorTimeout).
		Bold(true),
	KeyHint: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true),
	KeyDesc: lipgloss.NewStyle().
		Foreground(ColorMute),
	Overlay: lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorPrimary).
		Background(ColorPanel).
		Padding(1, 2),
	OverlayTitle: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true).
		Underline(true),
	TableHeader: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true).
		BorderBottom(true).
		BorderForeground(ColorBorder).
		BorderStyle(lipgloss.NormalBorder()),
	TableRow: lipgloss.NewStyle().
		Foreground(ColorText),
	TableRowSelected: lipgloss.NewStyle().
		Foreground(ColorBg).
		Background(ColorPrimary).
		Bold(true),
	InputPrompt: lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true),
}

var (
	BrandStyle            = styles.Brand
	TitleStyle            = styles.Title
	SubtitleStyle         = styles.Subtitle
	MuteStyle             = styles.Mute
	DimStyle              = styles.Dim
	TextStyle             = styles.Text
	AccentStyle           = styles.Accent
	PanelStyle            = styles.Panel
	PanelFocusedStyle     = styles.PanelFocused
	PanelTitleStyle       = styles.PanelTitle
	TabActiveStyle        = styles.TabActive
	TabInactiveStyle      = styles.TabInactive
	TabMnemonicStyle      = styles.TabMnemonic
	HeaderBarStyle        = styles.HeaderBar
	FooterBarStyle        = styles.FooterBar
	RuleStyle             = styles.Rule
	SelectedStyle         = styles.Selected
	RowHighlightStyle     = styles.RowHighlight
	CursorStyle           = styles.Cursor
	StatusOkStyle         = styles.StatusOk
	StatusWarnStyle       = styles.StatusWarn
	StatusErrStyle        = styles.StatusErr
	StatusInfoStyle       = styles.StatusInfo
	StatusMuteStyle       = styles.StatusMute
	StatusTimeoutStyle    = styles.StatusTimeout
	KeyHintStyle          = styles.KeyHint
	KeyDescStyle          = styles.KeyDesc
	OverlayStyle          = styles.Overlay
	OverlayTitleStyle     = styles.OverlayTitle
	TableHeaderStyle      = styles.TableHeader
	TableRowStyle         = styles.TableRow
	TableRowSelectedStyle = styles.TableRowSelected
	InputPromptStyle      = styles.InputPrompt
)

func (s styleSet) Separator(width int) string {
	if width <= 0 {
		return ""
	}
	rule := ""
	for i := 0; i < width; i++ {
		rule += "─"
	}
	return s.Rule.Render(rule)
}

func (styleSet) Pad(value string, width int) string {
	runes := []rune(value)
	if len(runes) == width {
		return value
	}
	if len(runes) > width {
		if width <= 1 {
			return string(runes[:width])
		}
		return string(runes[:width-1]) + "…"
	}
	for len(runes) < width {
		runes = append(runes, ' ')
	}
	return string(runes)
}
