// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func clean(s string) string {
	return ansi.Strip(s)
}

func key(name string) tea.KeyMsg {
	switch name {
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "space", " ":
		return tea.KeyMsg{Type: tea.KeySpace}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(name)}
	}
}

func TestHelpCardAvoidsBridgeSessionCopy(t *testing.T) {
	help := Help{}
	help.Open()

	view := clean(help.Card())
	if strings.Contains(strings.ToLower(view), "bridge session") {
		t.Fatalf("help card should avoid bridge session jargon:\n%s", view)
	}
	if !strings.Contains(view, "Fullscreen task session view") {
		t.Fatalf("help card should describe the task session view:\n%s", view)
	}
}

func TestHelpCardDoesNotAdvertiseNoOpLogWrap(t *testing.T) {
	help := Help{}
	help.Open()

	view := clean(help.Card())
	if strings.Contains(strings.ToLower(view), "toggle line wrap") {
		t.Fatalf("help card should not advertise log wrapping until it is implemented:\n%s", view)
	}
}

func TestPanelRendersTitleBodyAndFocus(t *testing.T) {
	view := Panel{
		Title:   "Sandboxes",
		Body:    "sandbox table",
		Width:   40,
		Height:  8,
		Focused: true,
	}.View()
	plain := clean(view)

	for _, want := range []string{"Sandboxes", "sandbox table"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("panel missing %q:\n%s", want, plain)
		}
	}
	if Height(view) != 8 {
		t.Fatalf("panel height = %d, want 8\n%s", Height(view), plain)
	}
	if Width(view) != 40 {
		t.Fatalf("panel width = %d, want 40\n%s", Width(view), plain)
	}
}

func TestMetricChartUsesBraillePointRenderer(t *testing.T) {
	view := clean(MetricChart{
		Data:       []float64{0, 2, 4, 8, 4, 2, 0},
		Width:      16,
		Rows:       5,
		Tone:       ToneAccent,
		Format:     func(value float64) string { return "8ms" },
		StartLabel: "60s",
		EndLabel:   "now",
	}.View())

	for _, want := range []string{"8ms", "now", "0", "60s"} {
		if !strings.Contains(view, want) {
			t.Fatalf("metric chart missing %q:\n%s", want, view)
		}
	}
	if !containsBrailleRune(view) {
		t.Fatalf("metric chart should use braille graph output:\n%s", view)
	}
}

func TestMetricChartKeepsStructureAcrossTones(t *testing.T) {
	data := []float64{0, 1, 0, 2, 1, 0}
	accent := clean(MetricChart{Data: data, Width: 12, Rows: 3, Tone: ToneAccent}.View())
	success := clean(MetricChart{Data: data, Width: 12, Rows: 3, Tone: ToneSuccess}.View())

	if accent != success {
		t.Fatalf("metric chart structure should not depend on tone:\naccent:\n%s\nsuccess:\n%s", accent, success)
	}
}

func TestMetricChartLabelsZeroMaxAsZero(t *testing.T) {
	view := clean(MetricChart{
		Data:  []float64{0, 0, 0},
		Width: 6,
		Rows:  2,
		Format: func(value float64) string {
			if value == 0 {
				return "zero"
			}
			return "nonzero"
		},
	}.View())

	if !strings.Contains(view, "zero") || strings.Contains(view, "nonzero") {
		t.Fatalf("metric chart should label an all-zero series as zero:\n%s", view)
	}
}

func TestCompositeMetricChartRendersLineAndVolumeBars(t *testing.T) {
	view := clean(CompositeMetricChart{
		LineData:   []float64{2, 4, 8, 6, 3, 5},
		BarData:    []float64{1, 3, 0, 2, 4, 1},
		Width:      24,
		Rows:       8,
		LabelWidth: 14,
		StartLabel: "60s",
		EndLabel:   "now",
		BarLabel:   "traffic volume",
	}.View())

	for _, want := range []string{"100%", "50%", "0%", "now", "60s", "traffic volume"} {
		if !strings.Contains(view, want) {
			t.Fatalf("composite metric chart missing %q:\n%s", want, view)
		}
	}
	if !strings.ContainsAny(view, "╱╲─") {
		t.Fatalf("composite metric chart should render an upper line:\n%s", view)
	}
	if !strings.ContainsAny(view, "▁▂▃▄▅▆▇█") {
		t.Fatalf("composite metric chart should render lower volume bars:\n%s", view)
	}
}

func TestCompositeMetricChartKeepsSparseVolumeBarsSeparated(t *testing.T) {
	view := clean(CompositeMetricChart{
		LineData:   []float64{1, 2, 3, 4, 5},
		BarData:    []float64{3, 0, 0, 4, 0, 0, 2},
		Width:      36,
		Rows:       8,
		LabelWidth: 8,
		BarLabel:   "traffic",
	}.View())

	if strings.Contains(view, strings.Repeat("█", 5)) {
		t.Fatalf("sparse volume should render as separated bars, not smeared blocks:\n%s", view)
	}
	if got := strings.Count(view, "█"); got < 3 {
		t.Fatalf("sparse volume should still show each non-zero bucket, got %d bars:\n%s", got, view)
	}
}

func TestCompositeMetricChartSeparatesAdjacentVolumeBuckets(t *testing.T) {
	view := clean(CompositeMetricChart{
		LineData:   []float64{1, 2, 3, 4, 5},
		BarData:    []float64{2, 2, 2, 2, 2, 2, 2, 2},
		Width:      32,
		Rows:       8,
		LabelWidth: 8,
		BarLabel:   "traffic",
	}.View())

	if strings.Contains(view, "██") {
		t.Fatalf("adjacent volume buckets should remain visually separated:\n%s", view)
	}
	if got := strings.Count(view, "█"); got < 8 {
		t.Fatalf("adjacent volume buckets should remain visible, got %d bars:\n%s", got, view)
	}
}

func TestPanelWidthIncludesBorder(t *testing.T) {
	for _, width := range []int{12, 24, 40} {
		view := Panel{Title: "Box", Body: "body", Width: width}.View()
		if got := Width(view); got != width {
			t.Fatalf("panel width = %d, want %d\n%s", got, width, clean(view))
		}
	}
}

func containsBrailleRune(s string) bool {
	for _, r := range s {
		if r >= '\u2800' && r <= '\u28ff' {
			return true
		}
	}
	return false
}

func TestFormKeepsRequiredFieldOpen(t *testing.T) {
	form := NewForm("Test", []Field{{Label: "Name", Key: "name", Required: true}})

	form, _ = form.Update(tea.KeyMsg{Type: tea.KeyCtrlS})

	if form.Submitted() {
		t.Fatalf("form submitted with empty required field")
	}
	if !strings.Contains(form.View(40), "Name is required") {
		t.Fatalf("form should show required error:\n%s", form.View(40))
	}
}

func TestFormCyclesAndValidatesOptions(t *testing.T) {
	form := NewForm("Test", []Field{{Label: "Type", Key: "type", Required: true, Options: []string{"openai", "anthropic"}}})

	values := form.Values()
	if values["type"] != "openai" {
		t.Fatalf("default option = %q, want openai", values["type"])
	}

	form, _ = form.Update(tea.KeyMsg{Type: tea.KeyRight})
	values = form.Values()
	if values["type"] != "anthropic" {
		t.Fatalf("cycled option = %q, want anthropic", values["type"])
	}
}

func TestFormConstrainsInputWidth(t *testing.T) {
	form := NewForm("Test", []Field{{
		Label:       "Endpoint",
		Key:         "endpoint",
		Placeholder: "https://very-long-provider-endpoint.example.com/v1",
	}})

	view := form.View(32)
	for _, line := range strings.Split(view, "\n") {
		if got := Width(line); got > 32 {
			t.Fatalf("form line width = %d, want <= 32:\n%s\n\n%s", got, line, view)
		}
	}
}

func TestTableTitleRendersSeparator(t *testing.T) {
	view := TableTitle("Routes", 8)
	if !strings.Contains(view, "Routes") {
		t.Fatalf("table title missing label: %q", view)
	}
	if !strings.Contains(view, "────────") {
		t.Fatalf("table title missing separator: %q", view)
	}
}

func TestTUIRenderCodeRoutesThroughUIFacade(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	tuiDir := filepath.Dir(filepath.Dir(file))
	forbidden := forbiddenTUIRenderPatterns()

	err := filepath.WalkDir(tuiDir, func(path string, entry os.DirEntry, err error) error {
		return checkTUIRenderFile(t, tuiDir, path, entry, err, forbidden)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func forbiddenTUIRenderPatterns() []string {
	return []string{
		`internal/tui/styles`,
		`internal/tui/components`,
		`internal/tui/chrome`,
		"styles.",
		"components.",
		"chrome.",
		"lipgloss.NewStyle",
		"lipgloss.Join",
		".Render(",
		"renderBoxed(",
		"renderMetricChart(",
		"drawBox(",
		"drawBoxRaw(",
		"┌",
		"┐",
		"└",
		"┘",
		"│",
		"─",
		"╭",
		"╮",
		"╰",
		"╯",
	}
}

func checkTUIRenderFile(t *testing.T, tuiDir, path string, entry os.DirEntry, walkErr error, forbidden []string) error {
	t.Helper()
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() {
		if path == filepath.Join(tuiDir, "ui") {
			return filepath.SkipDir
		}
		return nil
	}
	if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, pattern := range forbidden {
		if strings.Contains(string(data), pattern) {
			t.Errorf("%s uses %q; route rendering through internal/tui/ui", path, pattern)
		}
	}
	return nil
}

func TestPanelClipsBodyToRequestedHeight(t *testing.T) {
	view := Panel{
		Title:  "Auth",
		Body:   "line1\nline2\nline3\nline4\nline5",
		Width:  24,
		Height: 5,
	}.View()
	plain := clean(view)

	if Height(view) != 5 {
		t.Fatalf("panel height = %d, want 5\n%s", Height(view), plain)
	}
	if strings.Contains(plain, "line3") || strings.Contains(plain, "line5") {
		t.Fatalf("panel body was not clipped:\n%s", plain)
	}
}

func TestTableRendersCursorRowsAndEmptyState(t *testing.T) {
	table := Table{
		Columns: []Column{{Title: "name", Width: 10}, {Title: "state", Width: 8}},
		Rows: []Row{
			{"vm-a", "ready"},
			{"vm-b", "failed"},
		},
		Selected: 1,
		Cursor:   true,
	}
	plain := clean(table.View())

	for _, want := range []string{"name", "state", "vm-a", "vm-b", "›"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("table missing %q:\n%s", want, plain)
		}
	}

	empty := clean((Table{Empty: "no rows"}).View())
	if !strings.Contains(empty, "no rows") {
		t.Fatalf("empty table missing message:\n%s", empty)
	}
}

func TestTableUpdateMovesPagesAndActivatesRows(t *testing.T) {
	table := Table{
		Columns: []Column{{Title: "name", Width: 10}},
		Rows: []Row{
			{"row-0"},
			{"row-1"},
			{"row-2"},
			{"row-3"},
		},
		Selected: 0,
		Height:   3,
		Cursor:   true,
	}

	var action TableAction
	table, action = table.Update(key("down"))
	if !action.Moved || table.Selected != 1 {
		t.Fatalf("down selected=%d moved=%v, want selected 1 and moved", table.Selected, action.Moved)
	}
	table, action = table.Update(key("pgdown"))
	if !action.Moved || table.Selected != 3 || table.Top != 2 {
		t.Fatalf("pgdown selected=%d top=%d moved=%v, want selected 3 top 2", table.Selected, table.Top, action.Moved)
	}
	view := clean(table.View())
	if strings.Contains(view, "row-0") || !strings.Contains(view, "row-2") || !strings.Contains(view, "row-3") {
		t.Fatalf("paged table rendered wrong rows:\n%s", view)
	}

	table, action = table.Update(key("enter"))
	if !action.Activated || action.Index != 3 || len(action.Row) != 1 || action.Row[0] != "row-3" {
		t.Fatalf("activate action = %#v, want row-3", action)
	}
}

func TestCheckboxListRendersStatesAndSelection(t *testing.T) {
	view := CheckboxList{
		Items: []Checkbox{
			{Label: "terminal", State: Checked, Detail: "linked"},
			{Label: "browser", State: Unchecked, Detail: "available"},
			{Label: "computer", State: Indeterminate, Detail: "linked elsewhere"},
			{Label: "gpu", State: Unchecked, Disabled: true, Detail: "unsupported"},
		},
		Selected: 2,
	}.View()
	plain := clean(view)

	for _, want := range []string{
		"[✓] terminal",
		"[ ] browser",
		"[-] computer",
		"[ ] gpu",
		"linked elsewhere",
		"›",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("checkbox list missing %q:\n%s", want, plain)
		}
	}
}

func TestCheckboxListUpdatesSelectionAndTogglesEnabledItems(t *testing.T) {
	list := CheckboxList{
		Items: []Checkbox{
			{ID: "terminal", Label: "terminal", State: Unchecked},
			{ID: "gpu", Label: "gpu", State: Unchecked, Disabled: true},
		},
		Selected: 0,
	}

	var action CheckboxAction
	list, action = list.Update(key("space"))
	if !action.Toggled || list.Items[0].State != Checked {
		t.Fatalf("space action=%#v state=%v, want checked toggle", action, list.Items[0].State)
	}
	list, action = list.Update(key("down"))
	if !action.Moved || list.Selected != 1 {
		t.Fatalf("down selected=%d moved=%v, want disabled row selected", list.Selected, action.Moved)
	}
	list, action = list.Update(key("enter"))
	if action.Toggled || list.Items[1].State != Unchecked {
		t.Fatalf("disabled toggle action=%#v state=%v, want unchanged", action, list.Items[1].State)
	}
}

func TestSelectListMovesAndSelectsOptions(t *testing.T) {
	list := SelectList{
		Options: []Option{
			{ID: "openai", Label: "OpenAI", Detail: "hosted"},
			{ID: "local", Label: "Local", Detail: "custom"},
		},
		Selected: 0,
	}

	var action SelectAction
	list, action = list.Update(key("down"))
	if !action.Moved || list.Selected != 1 {
		t.Fatalf("down selected=%d moved=%v, want option 1", list.Selected, action.Moved)
	}
	list, action = list.Update(key("enter"))
	if !action.Selected || action.Option.ID != "local" {
		t.Fatalf("select action = %#v, want local", action)
	}

	view := clean(list.View())
	if !strings.Contains(view, "(*) Local") || !strings.Contains(view, "custom") {
		t.Fatalf("select list missing selected option:\n%s", view)
	}
}

func TestTextAreaCapturesValueAndSubmitCancel(t *testing.T) {
	area := NewTextArea("Prompt", "describe task", 32, 3)
	area.SetValue("open settings")
	if area.Value() != "open settings" {
		t.Fatalf("textarea value = %q, want open settings", area.Value())
	}
	view := clean(area.View())
	if !strings.Contains(view, "Prompt") || !strings.Contains(view, "open settings") {
		t.Fatalf("textarea view missing title/value:\n%s", view)
	}

	var cmd tea.Cmd
	area, cmd = area.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd != nil {
		t.Fatalf("ctrl+s returned cmd, want nil")
	}
	if !area.Submitted() {
		t.Fatalf("ctrl+s should submit")
	}
	area.ResetSubmitted()
	if area.Submitted() {
		t.Fatalf("ResetSubmitted should clear submitted")
	}
	area, _ = area.Update(key("esc"))
	if !area.Canceled() {
		t.Fatalf("esc should cancel")
	}
}

func TestSelectAndCheckboxPageKeysUseFullListWhenHeightUnset(t *testing.T) {
	checks := CheckboxList{
		Items: []Checkbox{{Label: "a"}, {Label: "b"}, {Label: "c"}},
	}
	checks, _ = checks.Update(key("pgdown"))
	if checks.Selected != 2 {
		t.Fatalf("checkbox pgdown selected=%d, want end of list", checks.Selected)
	}

	selects := SelectList{
		Options: []Option{{Label: "a"}, {Label: "b"}, {Label: "c"}},
	}
	selects, _ = selects.Update(key("pgdown"))
	if selects.Selected != 2 {
		t.Fatalf("select pgdown selected=%d, want end of list", selects.Selected)
	}
}

func TestModalDimsBaseAndComposesCard(t *testing.T) {
	base := strings.Join([]string{
		"HEADER",
		"body line",
		"FOOTER",
	}, "\n")
	card := Panel{Title: "Dialog", Body: "form body", Width: 24, Height: 5}.View()

	view := Modal{
		Base:   base,
		Card:   card,
		Width:  40,
		Height: 9,
	}.View()
	plain := clean(view)

	for _, want := range []string{"HEADER", "Dialog", "form body", "FOOTER"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("modal missing %q:\n%s", want, plain)
		}
	}
	if Height(view) != 9 {
		t.Fatalf("modal height = %d, want 9\n%s", Height(view), plain)
	}
}

func TestModalRendersScrollableBodyAndCloses(t *testing.T) {
	modal := Modal{
		Base:       "base",
		Title:      "Details",
		Body:       "line-1\nline-2\nline-3\nline-4",
		Width:      50,
		Height:     14,
		CardWidth:  28,
		CardHeight: 7,
	}

	view := clean(modal.View())
	if !strings.Contains(view, "line-1") || strings.Contains(view, "line-4") {
		t.Fatalf("initial modal should show first page only:\n%s", view)
	}

	var action ModalAction
	modal, action = modal.Update(key("pgdown"))
	if !action.Moved || modal.Scroll == 0 {
		t.Fatalf("pgdown scroll=%d action=%#v, want movement", modal.Scroll, action)
	}
	view = clean(modal.View())
	if !strings.Contains(view, "line-4") {
		t.Fatalf("scrolled modal should show later lines:\n%s", view)
	}

	_, action = modal.Update(key("esc"))
	if !action.Closed {
		t.Fatalf("esc action=%#v, want closed", action)
	}
}

func TestModalFormRendersCardAndComposesOverDynamicBase(t *testing.T) {
	form := NewForm("Launch", []Field{{Label: "Name", Key: "name", Initial: "sbx-a"}})
	modalForm := NewModalForm(form, WithModalFormWidth(36), WithModalFormSuffix(Accent("ready")))

	card := clean(modalForm.Card())
	if !strings.Contains(card, "Launch") || !strings.Contains(card, "sbx-a") || !strings.Contains(card, "ready") {
		t.Fatalf("modal form card missing content:\n%s", card)
	}

	base := strings.Join([]string{"TOP", "body", "middle", "more", "BOTTOM"}, "\n")
	view := clean(modalForm.View(base, 72, 16))
	for _, want := range []string{"TOP", "Launch", "sbx-a", "BOTTOM"} {
		if !strings.Contains(view, want) {
			t.Fatalf("modal form view missing %q:\n%s", want, view)
		}
	}
}

func TestConfirmUpdatesFocusAndEmitsDecision(t *testing.T) {
	confirm := Confirm{Title: "Destroy", Message: "Destroy vm-a?", FocusConfirm: true}
	view := clean(confirm.View())
	if !strings.Contains(view, "Destroy vm-a?") || !strings.Contains(view, "Confirm") || !strings.Contains(view, "Cancel") {
		t.Fatalf("confirm render missing content:\n%s", view)
	}

	var action ConfirmAction
	confirm, action = confirm.Update(key("right"))
	if action.Confirmed || action.Canceled || confirm.FocusConfirm {
		t.Fatalf("right confirm=%#v focus=%v, want focus cancel", action, confirm.FocusConfirm)
	}
	_, action = confirm.Update(key("enter"))
	if !action.Canceled {
		t.Fatalf("enter on cancel action=%#v, want canceled", action)
	}
	_, action = (Confirm{FocusConfirm: true}).Update(key("y"))
	if !action.Confirmed {
		t.Fatalf("y action=%#v, want confirmed", action)
	}
}

func TestColumnsRenderSideBySideAndStacked(t *testing.T) {
	panes := []Pane{
		{Content: "left", Width: 10},
		{Content: "right", Width: 10},
	}

	wide := clean(Columns{Panes: panes, Width: 25, Gap: 1}.View())
	if !strings.Contains(wide, "left") || !strings.Contains(wide, "right") || strings.Contains(wide, "\n") {
		t.Fatalf("wide columns not side-by-side:\n%s", wide)
	}

	stacked := clean(Columns{Panes: panes, Width: 15, Gap: 1, StackBelow: 25}.View())
	lines := strings.Split(stacked, "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "left") || !strings.Contains(lines[1], "right") {
		t.Fatalf("narrow columns not stacked:\n%s", stacked)
	}
}

func TestColumnsDoNotRewrapRenderedPanels(t *testing.T) {
	left := Panel{Title: "Left", Body: "body", Width: 20, Height: 4}.View()
	right := Panel{Title: "Right", Body: "body", Width: 20, Height: 4}.View()

	joined := clean(Columns{
		Panes: []Pane{
			{Content: left, Width: 8},
			{Content: right, Width: 8},
		},
		Width: 17,
		Gap:   1,
	}.View())
	firstLine := strings.Split(joined, "\n")[0]
	if strings.Count(firstLine, "╭") != 2 || strings.Count(firstLine, "╮") != 2 {
		t.Fatalf("columns wrapped panel borders:\n%s", joined)
	}
}

func TestSplitTracksUsesFractionsAndFitsGaps(t *testing.T) {
	widths := SplitColumns(101,
		Track{Frac: 0.5, Min: 20},
		Track{Frac: 0.25, Min: 10},
		Track{Frac: 0.25, Min: 10},
	)

	if got := widths[0] + widths[1] + widths[2] + 2; got != 101 {
		t.Fatalf("widths plus gaps = %d, want 101: %#v", got, widths)
	}
	if widths[0] <= widths[1] || widths[1] != widths[2] {
		t.Fatalf("fractions not preserved: %#v", widths)
	}
}

func TestTableColumnWidthsAccountsForCursorAndSpacing(t *testing.T) {
	widths := TableColumnWidths(52, true,
		Track{Frac: 0.25, Min: 6},
		Track{Frac: 0.75, Min: 12},
	)

	inner := PanelInnerWidth(52)
	if got := widths[0] + widths[1] + 1 + 2; got != inner {
		t.Fatalf("table columns plus cursor/spacing = %d, want inner width %d: %#v", got, inner, widths)
	}
}

func TestTabsSkipDisabledItems(t *testing.T) {
	tabs := Tabs{
		Items: []Tab{
			{ID: "tasks", Label: "Tasks"},
			{ID: "logs", Label: "Logs", Disabled: true},
			{ID: "settings", Label: "Settings"},
		},
		Active: 0,
	}
	tabs = tabs.Update(key("right"))
	if tabs.Active != 2 {
		t.Fatalf("active tab = %d, want 2", tabs.Active)
	}
	view := clean(tabs.View())
	if !strings.Contains(view, "Tasks") || !strings.Contains(view, "Settings") {
		t.Fatalf("tabs missing labels:\n%s", view)
	}
}

func TestHeaderTabbedRendersSameWorkspaceStripAsSimpleMode(t *testing.T) {
	header := Header{
		Tabs:   []string{"Tasks", "Sandboxes", "VMs", "Inference", "Logs", "Settings"},
		Active: 2,
		Context: HeaderContext{
			Version:     "0.1.0",
			Router:      "ok",
			Gateway:     "running :8090",
			Sandbox:     "grace-pipeline-20260520132317",
			Target:      "sbx-live -> vm-live",
			VMLink:      "linked",
			ActiveTasks: 1,
			Queued:      0,
		},
	}
	const width = 140
	raw := header.View(width)
	view := clean(raw)
	lines := strings.Split(view, "\n")
	assertAdvancedHeaderIdentity(t, lines, view)
	assertAdvancedHeaderWorkspace(t, lines, view)
	assertAdvancedHeaderTabs(t, lines, view)
	assertAdvancedHeaderRuleAndWidth(t, lines, view, width)
}

func assertAdvancedHeaderIdentity(t *testing.T, lines []string, view string) {
	t.Helper()
	if len(lines) != 4 {
		t.Fatalf("advanced header should render 4 rows (identity + workspace + tabs + rule), got %d:\n%s", len(lines), view)
	}

	for _, want := range []string{"OCA CLI", "v 0.1.0", "gateway:", "running :8090", "router:", "ok"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("identity row missing %q:\n%s", want, lines[0])
		}
	}
	if !strings.HasPrefix(lines[0], " OCA CLI  v 0.1.0") {
		t.Errorf("header brand/version should stay together on the left edge:\n%s", lines[0])
	}
}

func assertAdvancedHeaderWorkspace(t *testing.T, lines []string, view string) {
	t.Helper()
	if strings.Contains(lines[1], "v 0.1.0") {
		t.Errorf("workspace row should not repeat version metadata:\n%s", lines[1])
	}
	for _, want := range []string{"target: sbx-live -> vm-live", "task:", "1 active", "0 queued"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("workspace row missing %q:\n%s", want, lines[1])
		}
	}
	if strings.Contains(lines[1], "linked") || strings.Contains(lines[1], "vm:") {
		t.Errorf("advanced workspace row should render target without VMLink/linked chips:\n%s", lines[1])
	}
	for _, banned := range []string{"[1]Tasks", "[2]Sandboxes", "[3]VMs", "[4]Inference", "[5]Logs", "[6]Settings"} {
		if strings.Contains(lines[1], banned) {
			t.Errorf("advanced workspace row should match simple mode and omit tab label %q:\n%s", banned, lines[1])
		}
	}
}

func assertAdvancedHeaderTabs(t *testing.T, lines []string, view string) {
	t.Helper()
	for _, want := range []string{"[1]Tasks", "[2]Sandboxes", "[3]VMs", "[4]Inference", "[5]Logs", "[6]Settings"} {
		if !strings.Contains(lines[2], want) {
			t.Errorf("tab row missing tab label %q:\n%s", want, lines[2])
		}
	}
	for _, banned := range []string{"sandbox:", "grace-pipeline-20260520132317"} {
		if strings.Contains(view, banned) {
			t.Errorf("header should not render sandbox chip %q:\n%s", banned, view)
		}
	}
}

func assertAdvancedHeaderRuleAndWidth(t *testing.T, lines []string, view string, width int) {
	t.Helper()
	if strings.TrimSpace(strings.ReplaceAll(lines[3], "─", "")) != "" {
		t.Errorf("fourth row should be a horizontal rule, got: %q", lines[3])
	}

	for i, line := range lines {
		if got := Width(line); got != width {
			t.Errorf("line %d width = %d, want %d:\n%s", i, got, width, line)
		}
	}
}

func TestHeaderSimpleRendersTwoRowsWithoutTabStrip(t *testing.T) {
	header := Header{
		Context: HeaderContext{
			Version:     "dev",
			Router:      "ok",
			Gateway:     "running :8090",
			Sandbox:     "sbx-live",
			Target:      "sbx-live -> vm-live",
			VMLink:      "unlinked",
			ActiveTasks: 0,
			Queued:      0,
		},
	}
	view := clean(header.View(140))
	lines := strings.Split(view, "\n")
	if len(lines) != 3 {
		t.Fatalf("simple header should render 3 rows matching advanced header height, got %d:\n%s", len(lines), view)
	}
	if !strings.HasPrefix(lines[0], " OCA CLI  v dev") || !strings.Contains(lines[0], "gateway:") || !strings.Contains(lines[0], "router:") {
		t.Errorf("identity row missing expected chips:\n%s", lines[0])
	}
	if strings.Contains(lines[1], "v dev") {
		t.Errorf("workspace row should not repeat version metadata:\n%s", lines[1])
	}
	if !strings.Contains(lines[1], "target: sbx-live -> vm-live") || !strings.Contains(lines[1], "task: 0 active") {
		t.Errorf("workspace row missing expected chips:\n%s", lines[1])
	}
	if strings.Contains(view, "sandbox:") {
		t.Errorf("simple header should not render sandbox chip:\n%s", view)
	}
	for _, banned := range []string{"[1]Tasks", "[2]Sandboxes"} {
		if strings.Contains(view, banned) {
			t.Errorf("simple header should not render tab strip; found %q:\n%s", banned, view)
		}
	}
}

func TestHeaderWorkspaceStripIgnoresTabs(t *testing.T) {
	const width = 140
	header := Header{
		Tabs:   []string{"Tasks", "Sandboxes", "VMs", "Inference", "Logs", "Settings"},
		Active: 0,
		Context: HeaderContext{
			Version: "dev",
			Router:  "ok",
			Gateway: "running",
			Sandbox: "sbx",
			Target:  "sbx -> vm",
			VMLink:  "linked",
		},
	}
	view := clean(header.View(width))
	lines := strings.Split(view, "\n")
	if len(lines) != 4 {
		t.Fatalf("advanced header should render identity + workspace + tabs + rule, got %d rows:\n%s", len(lines), view)
	}

	if !strings.HasPrefix(lines[0], " OCA CLI  v dev") {
		t.Fatalf("header brand should remain left-aligned:\n%s", lines[0])
	}
	if !strings.Contains(lines[0], "router: ok") || !strings.Contains(lines[0], "gateway: running") {
		t.Fatalf("identity row missing expected status chips:\n%s", lines[0])
	}
	if strings.Contains(lines[1], "v dev") {
		t.Fatalf("workspace row should not repeat version metadata:\n%s", lines[1])
	}
	if !strings.Contains(lines[1], "target: sbx -> vm") || !strings.Contains(lines[1], "task: 0 active") || strings.Contains(lines[1], "vm: linked") {
		t.Fatalf("workspace row missing expected status chips:\n%s", lines[1])
	}
	for _, banned := range []string{"[1]Tasks", "[2]Sandboxes", "[3]VMs", "[4]Inference", "[5]Logs", "[6]Settings"} {
		if strings.Contains(lines[1], banned) {
			t.Fatalf("workspace strip should not include tab label %q:\n%s", banned, lines[1])
		}
	}
	if strings.Contains(view, "sandbox:") {
		t.Fatalf("sandbox should not render in the header:\n%s", view)
	}
}

func TestToastExpires(t *testing.T) {
	active := Toast{Message: "saved", At: time.Now(), TTL: time.Minute}
	if !active.Active() || !strings.Contains(clean(active.View()), "saved") {
		t.Fatalf("fresh toast should be active")
	}
	expired := Toast{Message: "old", At: time.Now().Add(-time.Minute), TTL: time.Second}
	if expired.Active() || expired.View() != "" {
		t.Fatalf("expired toast should not render")
	}
}

func TestHeaderChipDisconnectedIsNotOk(t *testing.T) {
	// Force a real color profile so styled output is distinguishable; the
	// default test renderer emits no ANSI, which would make every Render() a
	// plain string and the style comparison meaningless.
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	header := Header{Context: HeaderContext{Version: "dev", Router: "ok", Gateway: "disconnected"}}
	raw := header.View(120)
	if strings.Contains(raw, styles.StatusOk.Render("disconnected")) {
		t.Fatalf("gateway 'disconnected' must not render with the Ok style (substring match regression):\n%q", raw)
	}
}
