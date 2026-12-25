// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent_context

import (
	"strings"
	"testing"
)

func TestActionsDoc(t *testing.T) {
	doc := ActionsDoc()
	if doc == "" {
		t.Fatal("ActionsDoc() returned empty string")
	}
	for _, want := range []string{"Browser:", "Computer:", "Terminal:", "run_command <shell_command>"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ActionsDoc() = %q, want %q", doc, want)
		}
	}
}
