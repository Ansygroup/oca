// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"sync"
	"testing"
	"time"
)

func TestTelemetrySnapshotAggregatesPerSecond(t *testing.T) {
	tel := newTelemetry()
	base := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	tel.record(RequestRecord{Time: base, Alias: "noca/planning", Model: "m1", Provider: "p1", LatMS: 100, StatusCode: 200})
	tel.record(RequestRecord{Time: base.Add(200 * time.Millisecond), Alias: "noca/planning", Model: "m1", Provider: "p1", LatMS: 300, StatusCode: 500})
	tel.record(RequestRecord{Time: base.Add(time.Second), Alias: "noca/general", Model: "m2", Provider: "p1", LatMS: 50, StatusCode: 200})

	snap := tel.snapshot(base.Add(2 * time.Second))

	if len(snap.Metrics) != 2 {
		t.Fatalf("metrics buckets = %d, want 2", len(snap.Metrics))
	}
	first := snap.Metrics[0]
	if first.ReqS != 2 {
		t.Errorf("first bucket req_s = %v, want 2", first.ReqS)
	}
	if first.ErrPct != 50 {
		t.Errorf("first bucket err_pct = %v, want 50", first.ErrPct)
	}
	if first.P50MS != 300 {
		t.Errorf("first bucket p50_ms = %v, want 300", first.P50MS)
	}
	if got := len(snap.RouteMetrics["noca/planning"]); got != 1 {
		t.Errorf("route_metrics[planning] buckets = %d, want 1", got)
	}
	if got := len(snap.RouteMetrics["noca/general"]); got != 1 {
		t.Errorf("route_metrics[general] buckets = %d, want 1", got)
	}
}

func TestTelemetrySnapshotRecentAndStatus(t *testing.T) {
	tel := newTelemetry()
	base := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	tel.record(RequestRecord{Time: base, Method: "POST", Path: "/v1/chat/completions", Alias: "a", Model: "m", LatMS: 10, StatusCode: 200})
	tel.record(RequestRecord{Time: base.Add(time.Second), Method: "POST", Path: "/v1/chat/completions", Alias: "a", Model: "m", LatMS: 20, StatusCode: 502})

	snap := tel.snapshot(base.Add(2 * time.Second))
	if len(snap.Recent) != 2 {
		t.Fatalf("recent = %d, want 2", len(snap.Recent))
	}
	if snap.Recent[0].Status != "ok" {
		t.Errorf("recent[0] status = %q, want ok", snap.Recent[0].Status)
	}
	if snap.Recent[1].Status != "error" {
		t.Errorf("recent[1] status = %q, want error", snap.Recent[1].Status)
	}
	ps := snap.ProviderStats
	if _, ok := ps[""]; !ok && len(ps) == 0 {
		t.Errorf("provider stats should be populated")
	}
}

func TestTelemetryDropsSamplesOutsideWindow(t *testing.T) {
	tel := newTelemetry()
	base := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	tel.record(RequestRecord{Time: base, Alias: "a", LatMS: 10, StatusCode: 200})
	tel.record(RequestRecord{Time: base.Add(10 * time.Minute), Alias: "a", LatMS: 10, StatusCode: 200})

	snap := tel.snapshot(base.Add(10 * time.Minute))
	for _, m := range snap.Metrics {
		if m.Time.Before(base.Add(10*time.Minute - metricBucketWindow)) {
			t.Fatalf("metric outside window leaked: %v", m.Time)
		}
	}
	if len(snap.Recent) != 1 {
		t.Fatalf("recent kept stale request: %d", len(snap.Recent))
	}
}

func TestTelemetryRecentIsCapped(t *testing.T) {
	tel := newTelemetry()
	base := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	for i := 0; i < recentCap+50; i++ {
		tel.record(RequestRecord{Time: base.Add(time.Duration(i) * time.Millisecond), Alias: "a", LatMS: 1, StatusCode: 200})
	}
	snap := tel.snapshot(base.Add(time.Second))
	if len(snap.Recent) > recentCap {
		t.Fatalf("recent = %d, want <= %d", len(snap.Recent), recentCap)
	}
}

func TestTelemetryConcurrentRecord(t *testing.T) {
	tel := newTelemetry()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tel.record(RequestRecord{Time: time.Now(), Alias: "a", LatMS: 1, StatusCode: 200})
		}()
	}
	wg.Wait()
	_ = tel.snapshot(time.Now())
}
