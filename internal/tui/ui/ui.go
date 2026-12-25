// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package ui is the TUI design-system facade.
//
// It keeps tabs from hand-rolling panels, tables, checkbox rows, overlays,
// select lists, confirmations, and responsive joins. The package wraps the
// stateful controls for new work.
package ui

func NewForm(title string, fields []Field) Form {
	return newForm(title, fields)
}

func NewPalette(commands []PaletteCmd) Palette { return newPalette(commands) }

func NewHeader(tabs []string) Header { return Header{Tabs: tabs} }

func NewSpinner() Spinner { return newSpinner() }

func Hint(key, desc string) KeyHint { return KeyHint{Key: key, Desc: desc} }

func RenderHeader(header Header, width int) string { return header.View(width) }

func RenderFooter(footer Footer, width int) string { return footer.View(width) }

func PaletteCard(palette Palette) string { return palette.Card() }

func HelpCard(help Help) string { return help.Card() }
