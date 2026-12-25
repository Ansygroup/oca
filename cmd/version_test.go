// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"strings"
	"testing"

	"ansy/oca/internal/buildinfo"
)

func TestVersionCommandPrintsBuildInfo(t *testing.T) {
	oldVersion := buildinfo.Version
	oldCommit := buildinfo.Commit
	oldDate := buildinfo.Date
	buildinfo.Version = "1.2.3"
	buildinfo.Commit = "abc1234"
	buildinfo.Date = "2026-05-18T12:34:56Z"
	t.Cleanup(func() {
		buildinfo.Version = oldVersion
		buildinfo.Commit = oldCommit
		buildinfo.Date = oldDate
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetArgs([]string{"version"})

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	got := strings.TrimSpace(stdout.String())
	want := "noca 1.2.3 (commit: abc1234, built: 2026-05-18T12:34:56Z)"
	if got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestVersionCommandRejectsExtraArgs(t *testing.T) {
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetArgs([]string{"version", "extra"})

	if err := rootCmd.Execute(); err == nil {
		t.Fatal("Execute() error = nil, want error")
	}
}
