// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestActionsCommandPrintsActionCatalog(t *testing.T) {
	defer rootCmd.SetArgs(nil)

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetArgs([]string{"actions"})

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("Execute() returned error: %v", err)
	}

	output := stdout.String()
	for _, want := range []string{"Browser:", "Computer:", "Terminal:", "click <index>"} {
		if !strings.Contains(output, want) {
			t.Fatalf("stdout = %q, want %q", output, want)
		}
	}
	if strings.Contains(output, "not implemented") {
		t.Fatalf("stdout = %q, should not include stub text", output)
	}
}
