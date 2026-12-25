// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestFitTruncatesWideLines(t *testing.T) {
	out := Fit("0123456789", 4, 10)
	if w := Width(out); w != 4 {
		t.Fatalf("Fit width = %d, want 4; got %q", w, out)
	}
}

func TestFitCapsTallBlocks(t *testing.T) {
	in := strings.Join([]string{"a", "b", "c", "d", "e"}, "\n")
	out := Fit(in, 10, 3)
	if h := Height(out); h != 3 {
		t.Fatalf("Fit height = %d, want 3; got %q", h, out)
	}
}

func TestFitLeavesContentWithinBoundsUnchanged(t *testing.T) {
	in := strings.Join([]string{"hello", "world"}, "\n")
	if out := Fit(in, 20, 10); out != in {
		t.Fatalf("Fit changed in-bounds content: got %q want %q", out, in)
	}
}

func TestFitPreservesStyledWidth(t *testing.T) {
	styled := Accent("0123456789")
	out := Fit(styled, 4, 5)
	if w := Width(out); w != 4 {
		t.Fatalf("Fit styled width = %d, want 4", w)
	}
	if strings.Contains(ansi.Strip(out), "5") {
		t.Fatalf("Fit kept content beyond width: %q", ansi.Strip(out))
	}
}
