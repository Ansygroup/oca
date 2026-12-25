// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"regexp"
	"strings"
	"testing"
)

func TestSandboxNameIsRFC1123Friendly(t *testing.T) {
	generator := NewNameGeneratorWithSeed(7)

	name := generator.SandboxName()
	matched, err := regexp.MatchString(`^[a-z0-9]([-a-z0-9]*[a-z0-9])$`, name)
	if err != nil {
		t.Fatalf("MatchString() error = %v", err)
	}
	if !matched {
		t.Fatalf("name = %q, want RFC1123-friendly name", name)
	}
	if len(name) > 19 {
		t.Fatalf("name = %q has length %d, want OpenShell maximum 19", name, len(name))
	}
}

func TestSandboxNameIsDeterministicForSeed(t *testing.T) {
	generator := NewNameGeneratorWithSeed(7)

	if got := generator.SandboxName(); got != "swift-beam-n2tf6rz" {
		t.Fatalf("SandboxName() = %q", got)
	}
}

func TestSandboxNameVocabularyFitsWithoutTruncation(t *testing.T) {
	for _, word := range append(append([]string{}, sandboxAdjectives...), sandboxNouns...) {
		if len(word) > 5 {
			t.Fatalf("sandbox name word %q has length %d, want at most 5", word, len(word))
		}
	}
}

func TestSandboxNameSeededSequenceDoesNotRepeat(t *testing.T) {
	generator := NewNameGeneratorWithSeed(42)
	seen := make(map[string]struct{}, 10_000)
	for range 10_000 {
		name := generator.SandboxName()
		if _, exists := seen[name]; exists {
			t.Fatalf("SandboxName() repeated %q", name)
		}
		seen[name] = struct{}{}

		parts := strings.Split(name, "-")
		if len(parts) != 3 || len(parts[2]) != 7 {
			t.Fatalf("SandboxName() = %q, want adjective-noun-7-character suffix", name)
		}
		for _, char := range parts[2] {
			if !strings.ContainsRune(sandboxSuffixAlphabet, char) {
				t.Fatalf("SandboxName() suffix %q contains invalid character %q", parts[2], char)
			}
		}
	}
}
