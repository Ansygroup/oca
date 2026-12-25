// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

// Box-drawing glyphs for composing ASCII diagrams (e.g. the simple-mode
// topology) outside this package. Rendering code under internal/tui must
// route box-drawing through this facade rather than hard-coding the runes.
const (
	BoxTopLeft     = "┌"
	BoxTopRight    = "┐"
	BoxBottomLeft  = "└"
	BoxBottomRight = "┘"
	BoxVertical    = "│"
	BoxHorizontal  = "─"
)
