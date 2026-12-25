// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

// makeManyLogLines synthesizes N log lines, each of varying length, used to
// validate that the simple-mode log viewport scrolls vertically (more lines
// than visible) and horizontally (lines wider than the panel).
func makeManyLogLines(n int) []state.LogLine {
	out := make([]state.LogLine, n)
	base := time.Date(2026, 5, 6, 1, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		out[i] = state.LogLine{
			Time:   base.Add(time.Duration(i) * time.Second),
			Level:  state.LogInfo,
			Source: state.SourceCLI,
			Msg: fmt.Sprintf("line %02d %s", i,
				strings.Repeat("very-long-token ", 12)),
		}
	}
	return out
}

func TestSimpleLogVerticalScroll(t *testing.T) {
	rt := state.NewRuntime()
	var model tea.Model = New(rt)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 40})

	snap := state.Snapshot{Now: time.Now().UTC(), Logs: makeManyLogLines(80)}
	model, _ = model.Update(SnapshotMsg(snap))

	m := model.(Model)
	if !m.simpleLogReady {
		t.Fatal("viewport should be initialised after WindowSizeMsg")
	}
	if !m.simpleLogFollow {
		t.Fatal("follow should default to true")
	}
	bottomY := m.simpleLogVP.YOffset

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = model.(Model)
	if m.simpleLogVP.YOffset >= bottomY {
		t.Errorf("Up in focused Log should reduce YOffset; got %d (was %d)", m.simpleLogVP.YOffset, bottomY)
	}
	if m.simpleLogFollow {
		t.Error("follow should turn off after manual scroll up")
	}

	scrolledY := m.simpleLogVP.YOffset
	newSnap := state.Snapshot{Now: time.Now().UTC(), Logs: append(snap.Logs, makeManyLogLines(5)...)}
	model, _ = model.Update(SnapshotMsg(newSnap))
	m = model.(Model)
	if m.simpleLogVP.YOffset != scrolledY {
		t.Errorf("scroll position should persist across snapshots while follow is off; got %d want %d",
			m.simpleLogVP.YOffset, scrolledY)
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnd})
	m = model.(Model)
	if !m.simpleLogFollow {
		t.Error("End should re-enable follow")
	}

	model, _ = model.Update(SnapshotMsg(state.Snapshot{Now: time.Now().UTC(), Logs: append(newSnap.Logs, makeManyLogLines(5)...)}))
	m = model.(Model)
	if !m.simpleLogVP.AtBottom() {
		t.Error("with follow on, viewport should track new lines and stay at bottom")
	}
}

func TestSimpleLogHorizontalScroll(t *testing.T) {
	rt := state.NewRuntime()
	var model tea.Model = New(rt)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 40})

	snap := state.Snapshot{Now: time.Now().UTC(), Logs: makeManyLogLines(20)}
	model, _ = model.Update(SnapshotMsg(snap))

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	m := model.(Model)
	if pct := m.simpleLogVP.HorizontalScrollPercent(); pct == 0 {
		t.Errorf("Shift+Right should advance horizontal scroll; got pct=%f", pct)
	}

	pctRight := m.simpleLogVP.HorizontalScrollPercent()
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftLeft})
	m = model.(Model)
	if pct := m.simpleLogVP.HorizontalScrollPercent(); pct >= pctRight {
		t.Errorf("Shift+Left should retract horizontal scroll; got %f (was %f)", pct, pctRight)
	}
}

func TestSimpleTabFocusRoutesArrowKeysToSections(t *testing.T) {
	rt := state.NewRuntime()
	var model tea.Model = New(rt)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 40})
	model, _ = model.Update(SnapshotMsg(state.Snapshot{Now: time.Now().UTC(), Logs: makeManyLogLines(40)}))

	row0 := model.(Model).simpleRow
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	if model.(Model).simpleRow == row0 {
		t.Error("Down should advance Config row")
	}

	row1 := model.(Model).simpleRow
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	m := model.(Model)
	if m.simpleRow != row1 {
		t.Errorf("Down in focused reserved pane should not move Config row; got %d want %d", m.simpleRow, row1)
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	yBefore := model.(Model).simpleLogVP.YOffset
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = model.(Model)
	if m.simpleRow != row1 {
		t.Errorf("Up in focused Log should not move Config row; got %d want %d", m.simpleRow, row1)
	}
	if m.simpleLogVP.YOffset >= yBefore {
		t.Error("Up in focused Log should scroll the log up")
	}
}

func TestAdvancedLogsTabScrollsVerticallyAndHorizontally(t *testing.T) {
	var model tea.Model = New(state.NewRuntime())
	model, _ = model.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	model, _ = model.Update(SnapshotMsg(state.Snapshot{Now: time.Now().UTC(), Logs: makeManyLogLines(80)}))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("5")})

	// Render once so the logs viewport has its content and dimensions before
	// the scroll key is handled.
	_ = model.View()
	bottomY := model.(Model).logs.vp.YOffset

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	m := model.(Model)
	if m.logs.follow {
		t.Fatal("PgUp should disable follow in the advanced Logs tab")
	}
	if m.logs.vp.YOffset >= bottomY {
		t.Fatalf("PgUp should move advanced Logs viewport up; got %d was %d", m.logs.vp.YOffset, bottomY)
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	m = model.(Model)
	if pct := m.logs.vp.HorizontalScrollPercent(); pct == 0 {
		t.Fatalf("Shift+Right should horizontally scroll advanced Logs; got pct=%f", pct)
	}
}

func TestLowerLogPaneScrollsHorizontally(t *testing.T) {
	logs := makeManyLogLines(40)
	for i := range logs {
		logs[i].Source = state.SourceBridge
		logs[i].RunID = "run_scroll"
	}
	var model tea.Model = New(state.NewRuntime())
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 44})
	model, _ = model.Update(SnapshotMsg(state.Snapshot{Now: time.Now().UTC(), Logs: logs}))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})

	m := model.(Model)
	before := stripANSI(m.renderLowerLogPane(120, m.lowerLogPaneHeight(m.bodyHeight())))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	m = model.(Model)
	afterRight := stripANSI(m.renderLowerLogPane(120, m.lowerLogPaneHeight(m.bodyHeight())))
	if afterRight == before {
		t.Fatal("Shift+Right should change the lower log pane's visible horizontal window")
	}

	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftLeft})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftLeft})
	m = model.(Model)
	afterLeft := stripANSI(m.renderLowerLogPane(120, m.lowerLogPaneHeight(m.bodyHeight())))
	if afterLeft != before {
		t.Fatal("Shift+Left should restore the lower log pane's initial horizontal window")
	}
}

func TestLogsScreenIngestLogLineAppendsAndRebuilds(t *testing.T) {
	ls := newLogsScreen()
	ls.Resize(120, 30)
	line := state.LogLine{
		Time:   time.Date(2026, 5, 6, 1, 2, 3, 0, time.UTC),
		Level:  state.LogInfo,
		Source: state.SourceCLI,
		Msg:    "streamed line",
	}

	ls.IngestLogLine(line)
	if len(ls.snap.Logs) != 1 {
		t.Fatalf("len(logs) = %d, want 1", len(ls.snap.Logs))
	}
	if ls.snap.Logs[0].Msg != "streamed line" {
		t.Fatalf("ingested msg = %q, want streamed line", ls.snap.Logs[0].Msg)
	}
	if !strings.Contains(ls.vp.View(), "streamed line") {
		t.Fatalf("viewport missing ingested line: %q", ls.vp.View())
	}

	ls.follow = false
	ls.IngestLogLine(state.LogLine{
		Time:   line.Time.Add(time.Second),
		Level:  state.LogWarn,
		Source: state.SourceBridge,
		Msg:    "second line",
	})
	if len(ls.snap.Logs) != 2 {
		t.Fatalf("len(logs) = %d, want 2", len(ls.snap.Logs))
	}
	if !strings.Contains(ls.vp.View(), "second line") {
		t.Fatalf("viewport should rebuild with follow off; got %q", ls.vp.View())
	}
}

func TestLogsShortHelpDoesNotAdvertiseNoOpWrap(t *testing.T) {
	for _, hint := range newLogsScreen().ShortHelp() {
		if hint.Key == "w" || strings.Contains(strings.ToLower(hint.Desc), "wrap") {
			t.Fatalf("logs short help should not advertise wrap until it is implemented: %#v", hint)
		}
	}
}

func TestAdvancedLogLineFieldsRenderDeterministically(t *testing.T) {
	line := state.LogLine{
		Time:   time.Date(2026, 5, 6, 1, 2, 3, 0, time.UTC),
		Level:  state.LogInfo,
		Source: state.SourceBridge,
		Msg:    "task progress",
		Fields: map[string]string{
			"zeta":  "last",
			"alpha": "first",
			"mid":   "middle",
		},
	}

	got := stripANSI(formatLine(line, false))
	wantOrder := regexp.MustCompile(`task progress alpha=first mid=middle zeta=last$`)
	if !wantOrder.MatchString(got) {
		t.Fatalf("fields should render in stable key order; got %q", got)
	}

	for i := 0; i < 100; i++ {
		if next := stripANSI(formatLine(line, false)); next != got {
			t.Fatalf("formatLine should be deterministic; first %q next %q", got, next)
		}
	}

	gotJSON := stripANSI(formatLine(line, true))
	wantJSONOrder := regexp.MustCompile(`"alpha":"first","mid":"middle","zeta":"last"\}$`)
	if !wantJSONOrder.MatchString(gotJSON) {
		t.Fatalf("json fields should render in stable key order; got %q", gotJSON)
	}
}

func TestAdvancedLogLineJSONModeRendersParseableJSON(t *testing.T) {
	line := state.LogLine{
		Time:   time.Date(2026, 5, 6, 1, 2, 3, 0, time.UTC),
		Level:  state.LogWarn,
		Source: state.SourceBridge,
		RunID:  "run-json",
		Msg:    `quoted "message"`,
		Fields: map[string]string{
			"path": `C:\tmp\quoted "value"`,
		},
	}

	got := stripANSI(formatLine(line, true))

	var fields map[string]string
	if err := json.Unmarshal([]byte(got), &fields); err != nil {
		t.Fatalf("JSON-mode log line should parse as JSON, got %q: %v", got, err)
	}
	if fields["msg"] != line.Msg || fields["path"] != line.Fields["path"] {
		t.Fatalf("JSON-mode log line lost escaped values: %#v", fields)
	}
}
