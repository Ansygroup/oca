// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package strutil

import "testing"

func TestFirstNonEmptyReturnsFirstNonBlankValue(t *testing.T) {
	got := FirstNonEmpty("", " \t ", "alpha", "beta")
	if got != "alpha" {
		t.Fatalf("FirstNonEmpty() = %q, want alpha", got)
	}
}

func TestFirstNonEmptyReturnsEmptyWhenAllValuesBlank(t *testing.T) {
	got := FirstNonEmpty("", "  ")
	if got != "" {
		t.Fatalf("FirstNonEmpty() = %q, want empty", got)
	}
}
