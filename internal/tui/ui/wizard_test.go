// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"strings"
	"testing"
)

func TestWizardAdvancesThroughStepsAndCompletes(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "x"}}},
		{ID: "two", Title: "Two", Fields: []Field{{Label: "B", Key: "b", Initial: "y"}}},
	})

	w, _ = w.Update(key("ctrl+s"))
	if w.Completed() {
		t.Fatal("should not complete after first step")
	}
	w, _ = w.Update(key("ctrl+s"))
	if !w.Completed() {
		t.Fatal("wizard should complete after final step")
	}
	vals := w.Values()
	if vals["a"] != "x" || vals["b"] != "y" {
		t.Fatalf("accumulated values wrong: %#v", vals)
	}
}

func TestWizardBackPreservesEarlierValues(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "first"}}},
		{ID: "two", Title: "Two", Fields: []Field{{Label: "B", Key: "b", Initial: "second"}}},
	})
	w, _ = w.Update(key("ctrl+s")) // advance to step two
	w, _ = w.Update(key("ctrl+b")) // back to step one
	if w.Completed() || w.Canceled() {
		t.Fatal("going back should not finish the wizard")
	}
	if !strings.Contains(stripANSIWizard(w.View(60)), "One") {
		t.Fatalf("expected to be back on step One:\n%s", w.View(60))
	}
	// Going forward again must re-advance and complete, with earlier values intact.
	w, _ = w.Update(key("ctrl+s")) // step one → step two
	w, _ = w.Update(key("ctrl+s")) // step two → complete
	if !w.Completed() {
		t.Fatalf("wizard should complete after re-advancing through both steps")
	}
	vals := w.Values()
	if vals["a"] != "first" || vals["b"] != "second" {
		t.Fatalf("values not preserved across back/forward: %#v", vals)
	}
}

func TestWizardEscOnFirstStepCancels(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "x"}}},
	})
	w, _ = w.Update(key("esc"))
	if !w.Canceled() {
		t.Fatal("esc on first step should cancel")
	}
}

func stripANSIWizard(s string) string {
	return clean(s)
}

func TestWizardNextBranchesToTargetStep(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "kind", Title: "Kind", Fields: []Field{{Label: "K", Key: "k", Initial: "b"}},
			Next: func(v map[string]string) string {
				if v["k"] == "b" {
					return "branchB"
				}
				return "branchA"
			}},
		{ID: "branchA", Title: "A", Fields: []Field{{Label: "A", Key: "a", Initial: "1"}}},
		{ID: "branchB", Title: "B", Fields: []Field{{Label: "B", Key: "bb", Initial: "2"}}},
	})
	w, _ = w.Update(key("ctrl+s"))
	if w.Values()["bb"] != "2" {
		t.Fatalf("expected to land on branchB; values=%#v", w.Values())
	}
}

func TestWizardNextBranchesToOtherTargetStep(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "kind", Title: "Kind", Fields: []Field{{Label: "K", Key: "k", Initial: "a"}},
			Next: func(v map[string]string) string {
				if v["k"] == "b" {
					return "branchB"
				}
				return "branchA"
			}},
		{ID: "branchA", Title: "A", Fields: []Field{{Label: "A", Key: "a", Initial: "1"}}},
		{ID: "branchB", Title: "B", Fields: []Field{{Label: "B", Key: "bb", Initial: "2"}}},
	})
	w, _ = w.Update(key("ctrl+s"))
	if w.Values()["a"] != "1" {
		t.Fatalf("expected to land on branchA; values=%#v", w.Values())
	}
	if _, ok := w.Values()["bb"]; ok {
		t.Fatalf("should not have collected branchB value: %#v", w.Values())
	}
}

func TestWizardSkipsInvisibleSteps(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "x"}}},
		{ID: "skip", Title: "Skip", Fields: []Field{{Label: "S", Key: "s", Initial: "nope"}},
			Visible: func(v map[string]string) bool { return false }},
		{ID: "three", Title: "Three", Fields: []Field{{Label: "C", Key: "c", Initial: "z"}}},
	})
	w, _ = w.Update(key("ctrl+s")) // from one → should skip "skip" → "three"
	if !strings.Contains(stripANSIWizard(w.View(60)), "Three") {
		t.Fatalf("expected to skip invisible step and land on Three:\n%s", w.View(60))
	}
	w, _ = w.Update(key("ctrl+s")) // submit three → complete
	if !w.Completed() {
		t.Fatal("wizard should complete after last visible step")
	}
	if _, ok := w.Values()["s"]; ok {
		t.Fatalf("invisible step value should not be collected: %#v", w.Values())
	}
}

func TestWizardValidateBlocksAdvance(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "bad"}},
			Validate: func(v map[string]string) error {
				if v["a"] == "bad" {
					return fmt.Errorf("a is invalid")
				}
				return nil
			}},
		{ID: "two", Title: "Two", Fields: []Field{{Label: "B", Key: "b", Initial: "y"}}},
	})
	w, _ = w.Update(key("ctrl+s"))
	if w.Completed() {
		t.Fatal("validate should block advancing")
	}
	if !strings.Contains(stripANSIWizard(w.View(60)), "a is invalid") {
		t.Fatalf("expected validation error in view:\n%s", w.View(60))
	}
}

func TestWizardNoteRendersWithoutBlocking(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "x"}},
			Note: func(v map[string]string) (string, Tone) { return "heads up", ToneWarning }},
	})
	if !strings.Contains(stripANSIWizard(w.View(60)), "heads up") {
		t.Fatalf("expected note in view:\n%s", w.View(60))
	}
	w, _ = w.Update(key("ctrl+s"))
	if !w.Completed() {
		t.Fatal("note must not block completion")
	}
}

func TestWizardDynamicFieldsUseEarlierValues(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "pick", Title: "Pick", Fields: []Field{{Label: "Kind", Key: "kind", Initial: "fancy"}}},
		{ID: "opts", Title: "Opts",
			DynamicFields: func(v map[string]string) []Field {
				return []Field{{Label: "Model", Key: "model", Initial: v["kind"] + "-model"}}
			}},
	})
	w, _ = w.Update(key("ctrl+s")) // advance to opts; dynamic fields read kind
	if got := w.Values()["model"]; got != "fancy-model" {
		t.Fatalf("dynamic field should seed from earlier value, got %q", got)
	}
}

func TestWizardDynamicFieldsRefreshDependentDefaults(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{{
		ID: "provider", Title: "Provider",
		DynamicFields: func(values map[string]string) []Field {
			providerType := values["type"]
			if providerType == "" {
				providerType = "anthropic"
			}
			return []Field{
				{Label: "Type", Key: "type", Initial: providerType, Options: []string{"anthropic", "openai"}},
				{Label: "Key", Key: "key", Initial: strings.ToUpper(providerType) + "_API_KEY"},
			}
		},
	}})
	w, _ = w.Update(key("right"))
	if got := w.Values()["key"]; got != "OPENAI_API_KEY" {
		t.Fatalf("dependent key default = %q, want OPENAI_API_KEY", got)
	}
}

func TestWizardConfirmStepHasNoFields(t *testing.T) {
	w := NewWizard("Setup", []WizardStep{
		{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a", Initial: "x"}}},
		{ID: "review", Title: "Review",
			Note: func(v map[string]string) (string, Tone) { return "confirm a=" + v["a"], ToneText }},
	})
	w, _ = w.Update(key("ctrl+s")) // advance to review (no fields)
	if !strings.Contains(stripANSIWizard(w.View(60)), "confirm a=x") {
		t.Fatalf("review step should render its note:\n%s", w.View(60))
	}
	w, _ = w.Update(key("enter")) // confirm
	if !w.Completed() {
		t.Fatal("confirm step should complete on enter")
	}
}

func TestModalWizardRendersCard(t *testing.T) {
	w := NewWizard("Router Setup", []WizardStep{
		{ID: "one", Title: "Capability", Fields: []Field{{Label: "Capability", Key: "capability", Initial: "chat", Options: []string{"chat", "parser"}}}},
	})
	card := clean(NewModalWizard(w).Card())
	if !strings.Contains(card, "Router Setup") {
		t.Fatalf("modal wizard card should contain the wizard title:\n%s", card)
	}
	if !strings.Contains(card, "Capability") {
		t.Fatalf("modal wizard card should render the current step:\n%s", card)
	}
}

func TestModalWizardWidthClamping(t *testing.T) {
	w := NewWizard("X", []WizardStep{{ID: "one", Title: "One", Fields: []Field{{Label: "A", Key: "a"}}}})

	// Default sizing.
	def := NewModalWizard(w)
	if def.Width != 76 || def.ContentWidth != 72 {
		t.Fatalf("default sizing = %d/%d, want 76/72", def.Width, def.ContentWidth)
	}

	// Normal explicit width: ContentWidth = width - inset.
	normal := NewModalWizard(w, WithModalWizardWidth(36))
	if normal.Width != 36 || normal.ContentWidth != 32 {
		t.Fatalf("width 36 sizing = %d/%d, want 36/32", normal.Width, normal.ContentWidth)
	}

	// Tiny width: ContentWidth would be <= 0, must be clamped to >= 1 and < Width.
	tiny := NewModalWizard(w, WithModalWizardWidth(4))
	if tiny.ContentWidth < 1 || tiny.ContentWidth >= tiny.Width {
		t.Fatalf("tiny width clamp failed: width=%d content=%d", tiny.Width, tiny.ContentWidth)
	}
}
