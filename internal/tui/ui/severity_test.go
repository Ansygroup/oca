// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import "testing"

func TestClassifyExactMatch(t *testing.T) {
	cases := map[string]Severity{
		"ok":                 SeverityOk,
		"RUNNING":            SeverityOk, // case-insensitive
		"connected":          SeverityOk,
		"2xx":                SeverityOk,
		"stopped":            SeverityWarn,
		"loading":            SeverityWarn,
		"4xx":                SeverityWarn,
		"missing":            SeverityErr,
		"missing key":        SeverityErr,
		"status unavailable": SeverityErr,
		"5xx":                SeverityErr,
		"timeout":            SeverityTimeout,
		"canceled":           SeverityCanceled,
		"not configured":     SeverityMuted,
		"idle":               SeverityMuted,
		"unknown":            SeverityInfo,
		"totally-made-up":    SeverityInfo, // default
	}
	for in, want := range cases {
		if got := Classify(in); got != want {
			t.Errorf("Classify(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestClassifyDoesNotSubstringMatch(t *testing.T) {
	if got := Classify("disconnected"); got != SeverityInfo {
		t.Fatalf("Classify(%q) = %v, want SeverityInfo (must not substring-match 'connected')", "disconnected", got)
	}
}

func TestSeverityVisualsAreDistinctWhereExpected(t *testing.T) {
	if SeverityOk.Glyph() != "●" || SeverityErr.Glyph() != "✗" || SeverityTimeout.Glyph() != "⧗" || SeverityCanceled.Glyph() != "⊘" {
		t.Fatalf("severity glyphs changed unexpectedly: ok=%q err=%q timeout=%q canceled=%q",
			SeverityOk.Glyph(), SeverityErr.Glyph(), SeverityTimeout.Glyph(), SeverityCanceled.Glyph())
	}
}
