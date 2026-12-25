// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"ansy/oca/internal/tui/state"
)

func TestInferenceLivePanelRendersGraphShellWithoutTraffic(t *testing.T) {
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{Now: time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)})

	view := stripANSI(screen.renderSparklines(80, 14))

	if strings.Contains(view, "no data") {
		t.Fatalf("live panel should render an empty graph shell, got:\n%s", view)
	}
	for _, want := range []string{"Live Metrics · all routes · last 60s", "0 req", "no traffic observed", "latency", "traffic"} {
		if !strings.Contains(view, want) {
			t.Fatalf("live panel missing %q:\n%s", want, view)
		}
	}
}

func TestInferenceLivePanelRendersSharedTrafficGraph(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Metrics: []state.InferenceMetric{
			{Time: now.Add(-5 * time.Second), ReqS: 1, P50: 40},
			{Time: now.Add(-4 * time.Second), ReqS: 3, P50: 90},
			{Time: now.Add(-3 * time.Second), ReqS: 2, P50: 60},
			{Time: now.Add(-2 * time.Second), ReqS: 4, P50: 120},
		},
		Recent: []state.RecentRequest{
			{Time: now.Add(-2 * time.Second), Alias: "cua", Model: "nemotron", LatMS: 120, Status: "2xx"},
		},
	})

	view := stripANSI(screen.renderSparklines(80, 14))

	for _, want := range []string{"Live Metrics · all routes · last 60s", "latency", "traffic"} {
		if !strings.Contains(view, want) {
			t.Fatalf("live panel missing %q:\n%s", want, view)
		}
	}
	if !strings.ContainsAny(view, "▁▂▃▄▅▆▇█") {
		t.Fatalf("live panel should render traffic volume bars:\n%s", view)
	}
	if strings.Contains(view, "now ago") {
		t.Fatalf("live panel should not render impossible freshness text:\n%s", view)
	}
}

func TestInferenceLivePanelShowsOnlySelectedRouteTraffic(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Routes: []state.Route{
			{Alias: "noca/general"},
			{Alias: "noca/planning"},
		},
		Metrics: []state.InferenceMetric{
			{Time: now.Add(-3 * time.Second), ReqS: 2, P50: 80},
			{Time: now.Add(-2 * time.Second), ReqS: 4, P50: 120},
		},
		RouteMetrics: map[string][]state.InferenceMetric{
			"noca/planning": {
				{Time: now.Add(-3 * time.Second), ReqS: 2, P50: 80},
				{Time: now.Add(-2 * time.Second), ReqS: 4, P50: 120},
			},
		},
		Recent: []state.RecentRequest{
			{Time: now.Add(-2 * time.Second), Alias: "noca/planning", Status: "ok"},
		},
	})

	view := stripANSI(screen.renderSparklines(80, 14))

	if !strings.Contains(view, "Live Metrics · noca/general · last 60s") {
		t.Fatalf("graph should stay scoped to the highlighted route:\n%s", view)
	}
	if strings.ContainsAny(view, "▁▂▃▄▅▆▇█") {
		t.Fatalf("idle route should not borrow another route's traffic:\n%s", view)
	}
}

func TestInferenceLivePanelScopesToSelectedRouteWithTraffic(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Routes: []state.Route{
			{Alias: "noca/general"},
			{Alias: "noca/planning"},
		},
		RouteMetrics: map[string][]state.InferenceMetric{
			"noca/planning": {
				{Time: now.Add(-2 * time.Second), ReqS: 4, P50: 120},
			},
		},
		Recent: []state.RecentRequest{
			{Time: now.Add(-2 * time.Second), Alias: "noca/planning", Status: "ok"},
		},
	})
	screen.routeIdx = 1

	view := stripANSI(screen.renderSparklines(80, 14))

	if !strings.Contains(view, "Live Metrics · noca/planning · last 60s") {
		t.Fatalf("selected route with traffic should scope to that route:\n%s", view)
	}
}

func TestInferenceLivePanelCountsRecentOnlySelectedRouteTraffic(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Routes: []state.Route{
			{Alias: "noca/general"},
		},
		Recent: []state.RecentRequest{
			{Time: now.Add(-1 * time.Second), Alias: "noca/general", Model: "m", LatMS: 42, Status: "ok"},
		},
	})

	view := stripANSI(screen.renderSparklines(80, 14))

	for _, want := range []string{"1 req", "peak 1/s"} {
		if !strings.Contains(view, want) {
			t.Fatalf("live panel should count recent-only traffic %q:\n%s", want, view)
		}
	}
	if !strings.ContainsAny(view, "▁▂▃▄▅▆▇█") {
		t.Fatalf("live panel should render traffic bars for recent-only traffic:\n%s", view)
	}
}

func TestInferenceLivePanelUsesOneDominantLatencyChart(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Metrics: []state.InferenceMetric{
			{Time: now.Add(-3 * time.Second), ReqS: 1, P50: 20},
			{Time: now.Add(-2 * time.Second), ReqS: 3, P50: 90},
			{Time: now.Add(-1 * time.Second), ReqS: 2, P50: 40},
		},
	})

	view := stripANSI(screen.renderSparklines(110, 9))

	for _, want := range []string{"p50", "p95", "latency", "traffic"} {
		if !strings.Contains(view, want) {
			t.Fatalf("live panel missing %q:\n%s", want, view)
		}
	}
	if !containsBrailleRune(view) {
		t.Fatalf("live panel should render latency with a braille ntcharts sparkline:\n%s", view)
	}
	if strings.Contains(view, "latency trend + traffic volume") {
		t.Fatalf("live panel should not render the old composite chart heading:\n%s", view)
	}
	if strings.Contains(view, "latency p50") || strings.Contains(view, "traffic max") {
		t.Fatalf("live panel should avoid repeated metric words:\n%s", view)
	}
}

func TestInferenceLivePanelAlignsSparklineLabels(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Metrics: []state.InferenceMetric{
			{Time: now.Add(-2 * time.Second), ReqS: 2, P50: 80},
			{Time: now.Add(-1 * time.Second), ReqS: 4, P50: 120},
		},
	})

	view := stripANSI(screen.renderSparklines(100, 12))
	if !strings.Contains(view, "latency ") || !strings.Contains(view, "traffic ") {
		t.Fatalf("sparkline labels should use a fixed label column:\n%s", view)
	}
}

func TestTrafficSeriesUsesRecentRequestsBeforeRateSamples(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	metrics := make([]state.InferenceMetric, 8)
	for i := range metrics {
		metrics[i] = state.InferenceMetric{Time: now.Add(time.Duration(i-7) * time.Second), ReqS: 2}
	}
	recent := []state.RecentRequest{
		{Time: now.Add(-1 * time.Second), Alias: "noca/cua", Status: "2xx"},
		{Time: now, Alias: "noca/cua", Status: "2xx"},
	}

	got := trafficSeries(metrics, recent)

	nonZero := 0
	for _, value := range got {
		if value > 0 {
			nonZero++
		}
	}
	if nonZero != 2 || got[len(got)-2] != 1 || got[len(got)-1] != 1 {
		t.Fatalf("trafficSeries() = %#v, want sparse recent-request buckets", got)
	}
}

func TestMetricWindowAdvancesWithSnapshotTime(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	metrics := []state.InferenceMetric{{Time: now.Add(-1 * time.Second), ReqS: 1}}
	first := metricWindow(metrics, now)
	second := metricWindow(metrics, now.Add(10*time.Second))

	firstIdx, secondIdx := -1, -1
	for i := range first {
		if first[i].ReqS > 0 {
			firstIdx = i
		}
		if second[i].ReqS > 0 {
			secondIdx = i
		}
	}
	if firstIdx <= secondIdx {
		t.Fatalf("metric sample should slide left as Now advances, first=%d second=%d", firstIdx, secondIdx)
	}
}

func TestLatestInferenceLogKeepsScanningPastStaleInfo(t *testing.T) {
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Now: now,
		Logs: []state.LogLine{
			{Time: now.Add(-2 * time.Minute), Source: state.SourceInference, Level: state.LogWarn, Msg: "provider warning"},
			{Time: now.Add(-1 * time.Minute), Source: state.SourceInference, Level: state.LogInfo, Msg: "stale info"},
		},
	})

	line, ok := screen.latestInferenceLog()
	if !ok {
		t.Fatal("expected older inference warning to remain visible")
	}
	if line.Level != state.LogWarn || line.Msg != "provider warning" {
		t.Fatalf("latestInferenceLog = %#v, want older warning", line)
	}
}

func TestInferenceProvidersUseCompactTableWhenNarrow(t *testing.T) {
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Providers: []state.Provider{{
			Name:     "nvidia",
			Type:     "nvidia",
			Endpoint: "https://integrate.api.nvidia.com/v1",
			KeyLabel: "NVIDIA_API_KEY",
			Status:   "ok",
			Models:   []string{"model-a", "model-b"},
			P50ms:    12,
		}},
	})

	view := stripANSI(screen.renderProviders(56, 10))

	if strings.Contains(view, "p50") {
		t.Fatalf("narrow providers table should move p50 out of the table:\n%s", view)
	}
	for _, want := range []string{"endpoint", "NVIDIA_API_KEY", "type: nvidia", "models: model-a, model-b"} {
		if !strings.Contains(view, want) {
			t.Fatalf("providers panel missing %q:\n%s", want, view)
		}
	}
	for _, line := range strings.Split(view, "\n") {
		if lineWidth(line) > 56 {
			t.Fatalf("providers panel line width = %d, want <= 56: %q\n%s", lineWidth(line), line, view)
		}
	}
}

type fakeInferenceRuntime struct{}

func (fakeInferenceRuntime) AddProvider(string, string, string, string)                          {}
func (fakeInferenceRuntime) UpdateProvider(string, string, string, string)                       {}
func (fakeInferenceRuntime) RemoveProvider(string)                                               {}
func (fakeInferenceRuntime) TestProvider(string)                                                 {}
func (fakeInferenceRuntime) AddRoute(string, state.ProviderKind, string, string, int)            {}
func (fakeInferenceRuntime) UpdateRoute(string, string, state.ProviderKind, string, string, int) {}
func (fakeInferenceRuntime) RemoveRoute(string)                                                  {}
func (fakeInferenceRuntime) TestRoute(string)                                                    {}
func (fakeInferenceRuntime) StartRouter()                                                        {}
func (fakeInferenceRuntime) StopRouter()                                                         {}
func (fakeInferenceRuntime) RestartRouter()                                                      {}
func (fakeInferenceRuntime) SetupRoute(*state.NewProvider, string, state.ProviderKind, string, string, int) {
}

type capturingInferenceRuntime struct {
	fakeInferenceRuntime
	setupCalls   int
	lastNew      *state.NewProvider
	lastAlias    string
	lastProvider state.ProviderKind
	lastModel    string
	lastCap      string
	lastTimeout  int
}

func (c *capturingInferenceRuntime) SetupRoute(p *state.NewProvider, alias string, provider state.ProviderKind, model, capability string, timeoutSec int) {
	c.setupCalls++
	c.lastNew = p
	c.lastAlias = alias
	c.lastProvider = provider
	c.lastModel = model
	c.lastCap = capability
	c.lastTimeout = timeoutSec
}

func TestInferencePressingNLaunchesWizard(t *testing.T) {
	screen := newInferenceScreen(&capturingInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{})
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if !screen.CapturesGlobalKeys() {
		t.Fatal("pressing n should open the wizard and capture global keys")
	}
	overlay := stripANSI(screen.Overlay())
	if !strings.Contains(overlay, "Router Setup") {
		t.Fatalf("expected the router setup wizard overlay, got:\n%s", overlay)
	}
	if !strings.Contains(overlay, "Capability") {
		t.Fatalf("expected the wizard's first (capability) step, got:\n%s", overlay)
	}
}

func TestInferencePressingALaunchesWizard(t *testing.T) {
	screen := newInferenceScreen(&capturingInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{})
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	overlay := stripANSI(screen.Overlay())
	if !strings.Contains(overlay, "Router Setup") {
		t.Fatalf("pressing a should also open the setup wizard, got:\n%s", overlay)
	}
}

func lineWidth(line string) int {
	width := 0
	for range line {
		width++
	}
	return width
}

func TestInferenceRoutesTableShowsCapabilityColumn(t *testing.T) {
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Routes: []state.Route{
			// alias/provider/model deliberately avoid the substring "parser"
			// so finding it proves the cap column rendered the capability.
			{Alias: "noca/vision", ProviderID: "nvcf-omni", Model: "omni-vl", Capability: "parser", TimeoutSec: 30},
		},
	})

	view := stripANSI(screen.renderRoutes(90, 12))

	if !strings.Contains(view, "cap") {
		t.Fatalf("routes table should have a cap column header:\n%s", view)
	}
	if !strings.Contains(view, "parser") {
		t.Fatalf("routes table should render the route capability in the cap column:\n%s", view)
	}
}

func TestInferenceRoutesTableDefaultsEmptyCapabilityToChat(t *testing.T) {
	screen := newInferenceScreen(fakeInferenceRuntime{})
	screen.SetSnapshot(state.Snapshot{
		Routes: []state.Route{
			{Alias: "noca/general", ProviderID: "nvidia-prod", Model: "nemotron", Capability: "", TimeoutSec: 60},
		},
	})

	view := stripANSI(screen.renderRoutes(90, 12))

	if !strings.Contains(view, "chat") {
		t.Fatalf("routes table should show 'chat' for an empty capability:\n%s", view)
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

func wkey(s string) tea.KeyMsg {
	switch s {
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "ctrl+b":
		return tea.KeyMsg{Type: tea.KeyCtrlB}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
}

func advanceWizard(screen inferenceScreen) inferenceScreen {
	screen, _ = screen.Update(wkey("ctrl+s"))
	return screen
}

func TestSetupWizardChatBranchCallsSetupRouteWithNewProvider(t *testing.T) {
	rt := &capturingInferenceRuntime{}
	screen := newInferenceScreen(rt)
	screen.SetSnapshot(state.Snapshot{}) // no existing providers → provider_source defaults to create-new

	screen, _ = screen.Update(wkey("n")) // open wizard on Capability (default chat)
	screen = advanceWizard(screen)       // capability → provider_source (create new)
	screen = advanceWizard(screen)       // provider_source → provider_new (chat defaults)
	screen = advanceWizard(screen)       // provider_new → model (default first preset)
	screen = advanceWizard(screen)       // model → route (default alias/timeout)
	screen = advanceWizard(screen)       // route → review
	screen = advanceWizard(screen)       // review → complete

	if rt.setupCalls != 1 {
		t.Fatalf("expected one SetupRoute call, got %d", rt.setupCalls)
	}
	if rt.lastNew == nil || rt.lastNew.Type != "nvidia" {
		t.Fatalf("expected a new nvidia provider, got %#v", rt.lastNew)
	}
	if rt.lastCap != "chat" {
		t.Fatalf("expected chat capability, got %q", rt.lastCap)
	}
	if rt.lastModel == "" {
		t.Fatalf("expected a model to be chosen")
	}
}

func TestSetupWizardRefreshesKeyForSelectedProviderType(t *testing.T) {
	rt := &capturingInferenceRuntime{}
	screen := newInferenceScreen(rt)
	screen.SetSnapshot(state.Snapshot{})
	screen, _ = screen.Update(wkey("n"))
	screen = advanceWizard(screen)
	screen = advanceWizard(screen)
	screen, _ = screen.Update(wkey("tab"))
	screen, _ = screen.Update(wkey("right"))
	if got := screen.wizard.Values()["key"]; got != "OPENAI_API_KEY" {
		t.Fatalf("key env = %q, want OPENAI_API_KEY", got)
	}
	screen = advanceWizard(screen)
	screen = advanceWizard(screen)
	screen = advanceWizard(screen)
	screen = advanceWizard(screen)
	if rt.lastNew == nil || rt.lastNew.APIKeyEnv != "OPENAI_API_KEY" {
		t.Fatalf("new provider = %#v, want OPENAI_API_KEY", rt.lastNew)
	}
}

func TestSetupWizardReuseExistingProviderPassesNilNewProvider(t *testing.T) {
	rt := &capturingInferenceRuntime{}
	screen := newInferenceScreen(rt)
	screen.SetSnapshot(state.Snapshot{
		Providers: []state.Provider{{Name: "nvidia-prod", Type: "nvidia"}},
	})

	screen, _ = screen.Update(wkey("n")) // Capability (chat)
	screen = advanceWizard(screen)       // → provider_source (defaults to existing "nvidia-prod")
	// provider_new is skipped because an existing provider is selected
	screen = advanceWizard(screen) // → model
	screen = advanceWizard(screen) // → route
	screen = advanceWizard(screen) // → review
	screen = advanceWizard(screen) // complete

	if rt.setupCalls != 1 {
		t.Fatalf("expected one SetupRoute call, got %d", rt.setupCalls)
	}
	if rt.lastNew != nil {
		t.Fatalf("expected nil NewProvider when reusing existing, got %#v", rt.lastNew)
	}
}

func TestSetupWizardParserBranchEndToEnd(t *testing.T) {
	rt := &capturingInferenceRuntime{}
	screen := newInferenceScreen(rt)
	screen.SetSnapshot(state.Snapshot{}) // no existing providers

	screen, _ = screen.Update(wkey("n"))     // open wizard on Capability (chat)
	screen, _ = screen.Update(wkey("right")) // capability select chat → parser
	screen = advanceWizard(screen)           // capability → provider_source (create new)
	screen = advanceWizard(screen)           // provider_source → provider_new (parser)

	// provider_new requires a Base URL; focus moves name→type→base_url, then type it.
	screen, _ = screen.Update(wkey("tab")) // focus → provider_type
	screen, _ = screen.Update(wkey("tab")) // focus → base_url
	screen, _ = screen.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("https://api.nvcf.nvidia.com/v2/nvcf/pexec/functions/abc")})

	screen = advanceWizard(screen) // provider_new → model (omni-parser default)
	screen = advanceWizard(screen) // model → route (noca/parser, 30)
	screen = advanceWizard(screen) // route → review
	screen = advanceWizard(screen) // review → complete

	if rt.setupCalls != 1 {
		t.Fatalf("expected one SetupRoute call, got %d", rt.setupCalls)
	}
	if rt.lastNew == nil || rt.lastNew.Type != "nvcf" {
		t.Fatalf("expected a new nvcf provider, got %#v", rt.lastNew)
	}
	if strings.TrimSpace(rt.lastNew.BaseURL) == "" {
		t.Fatalf("expected a non-empty base URL for the parser provider, got %#v", rt.lastNew)
	}
	if rt.lastCap != "parser" {
		t.Fatalf("expected parser capability, got %q", rt.lastCap)
	}
	if rt.lastModel != "omni-parser" {
		t.Fatalf("expected omni-parser model, got %q", rt.lastModel)
	}
	if rt.lastAlias != "noca/parser" {
		t.Fatalf("expected noca/parser alias, got %q", rt.lastAlias)
	}
	if rt.lastTimeout != 30 {
		t.Fatalf("expected timeout 30, got %d", rt.lastTimeout)
	}
}

func TestSetupWizardSubmitSubstitutesCustomModel(t *testing.T) {
	rt := &capturingInferenceRuntime{}
	screen := newInferenceScreen(rt)
	screen.SetSnapshot(state.Snapshot{
		Providers: []state.Provider{{Name: "nvidia-prod", Type: "nvidia"}},
	})

	screen.submitWizard(map[string]string{
		"capability":      "chat",
		"provider_source": "nvidia-prod",
		"model":           customModelLabel,
		"model_custom":    "my/custom-model",
		"alias":           "noca/x",
		"timeout":         "60",
	})

	if rt.setupCalls != 1 {
		t.Fatalf("expected one SetupRoute call, got %d", rt.setupCalls)
	}
	if rt.lastModel != "my/custom-model" {
		t.Fatalf("expected custom model substitution, got %q", rt.lastModel)
	}
	if rt.lastNew != nil {
		t.Fatalf("expected nil NewProvider when reusing existing, got %#v", rt.lastNew)
	}
}

func TestSetupWizardRouteStepBlocksDuplicateAlias(t *testing.T) {
	rt := &capturingInferenceRuntime{}
	screen := newInferenceScreen(rt)
	screen.SetSnapshot(state.Snapshot{
		Providers: []state.Provider{{Name: "nvidia-prod", Type: "nvidia"}},
		Routes:    []state.Route{{Alias: "noca/general"}},
	})

	screen, _ = screen.Update(wkey("n")) // Capability (chat)
	screen = advanceWizard(screen)       // → provider_source (existing nvidia-prod)
	screen = advanceWizard(screen)       // → model
	screen = advanceWizard(screen)       // → route (default alias noca/general)
	// Attempting to advance past route must be blocked by the duplicate-alias Validate.
	screen = advanceWizard(screen) // route → blocked (stays on route)
	screen = advanceWizard(screen) // still blocked; never reaches review/complete

	if rt.setupCalls != 0 {
		t.Fatalf("expected SetupRoute to be blocked by duplicate alias, got %d calls", rt.setupCalls)
	}
}

func TestNVIDIAWizardDefaults(t *testing.T) {
	if got := defaultBaseURLHint("nvidia"); got != "optional · default https://integrate.api.nvidia.com" {
		t.Fatalf("NVIDIA endpoint hint = %q", got)
	}
	presets := modelPresets("nvidia", "chat")
	if len(presets) != 1 || presets[0] != "minimaxai/minimax-m3.1-flash" {
		t.Fatalf("NVIDIA chat presets = %v", presets)
	}
	if got := modelPresets("nvidia", "parser"); len(got) != 1 || got[0] != "omni-parser" {
		t.Fatalf("parser presets = %v", got)
	}
}
