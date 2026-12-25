// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"sort"
	"sync"
	"time"
)

const (
	recordRetention    = 5 * time.Minute
	recentCap          = 200
	maxRecords         = 5000
	metricBucketWindow = 64 * time.Second
	providerStatWindow = 60 * time.Second
)

// RequestRecord is a single proxied inference request as captured by the proxy.
type RequestRecord struct {
	Time       time.Time
	Method     string
	Path       string
	Alias      string
	Model      string
	Provider   string
	LatMS      int
	StatusCode int
}

type MetricSample struct {
	Time   time.Time `json:"time"`
	ReqS   float64   `json:"req_s"`
	P50MS  float64   `json:"p50_ms"`
	ErrPct float64   `json:"err_pct"`
}

type RecentRequest struct {
	Time   time.Time `json:"time"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Alias  string    `json:"alias"`
	Model  string    `json:"model"`
	LatMS  int       `json:"lat_ms"`
	Status string    `json:"status"`
}

type ProviderStat struct {
	ReqS   float64 `json:"req_s"`
	P50MS  float64 `json:"p50_ms"`
	ErrPct float64 `json:"err_pct"`
}

// TelemetrySnapshot is the aggregated view served by GET /metrics.
type TelemetrySnapshot struct {
	Metrics       []MetricSample            `json:"metrics"`
	Recent        []RecentRequest           `json:"recent"`
	RouteMetrics  map[string][]MetricSample `json:"route_metrics"`
	ProviderStats map[string]ProviderStat   `json:"provider_stats"`
}

type telemetry struct {
	mu      sync.Mutex
	records []RequestRecord
}

func newTelemetry() *telemetry { return &telemetry{} }

func (t *telemetry) record(rec RequestRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.records = append(t.records, rec)
	if len(t.records) > maxRecords {
		t.records = t.records[len(t.records)-maxRecords:]
	}
}

func (t *telemetry) snapshot(now time.Time) TelemetrySnapshot {
	live := t.liveRecords(now)
	snap := newTelemetrySnapshot()
	overall, perRoute, providerWindow := aggregateTelemetryRecords(&snap, live, now)
	if len(snap.Recent) > recentCap {
		snap.Recent = snap.Recent[len(snap.Recent)-recentCap:]
	}
	snap.Metrics = bucketsToSamples(overall)
	for alias, buckets := range perRoute {
		snap.RouteMetrics[alias] = bucketsToSamples(buckets)
	}
	for provider, b := range providerWindow {
		snap.ProviderStats[provider] = ProviderStat{
			ReqS: float64(len(b.lats)) / providerStatWindow.Seconds(), P50MS: float64(median(b.lats)), ErrPct: b.errPct(),
		}
	}
	return snap
}

func (t *telemetry) liveRecords(now time.Time) []RequestRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	live := make([]RequestRecord, 0, len(t.records))
	for _, rec := range t.records {
		if rec.Time.After(now.Add(-recordRetention)) {
			live = append(live, rec)
		}
	}
	t.records = append(t.records[:0], live...)
	return live
}

func newTelemetrySnapshot() TelemetrySnapshot {
	return TelemetrySnapshot{
		Metrics:       []MetricSample{},
		Recent:        []RecentRequest{},
		RouteMetrics:  map[string][]MetricSample{},
		ProviderStats: map[string]ProviderStat{},
	}
}

func aggregateTelemetryRecords(snap *TelemetrySnapshot, live []RequestRecord, now time.Time) (map[int64]*bucket, map[string]map[int64]*bucket, map[string]*bucket) {
	metricStart := now.Add(-metricBucketWindow)
	overall := map[int64]*bucket{}
	perRoute := map[string]map[int64]*bucket{}
	providerWindow := map[string]*bucket{}
	provStart := now.Add(-providerStatWindow)

	for _, rec := range live {
		snap.Recent = append(snap.Recent, RecentRequest{
			Time:   rec.Time,
			Method: rec.Method,
			Path:   rec.Path,
			Alias:  rec.Alias,
			Model:  rec.Model,
			LatMS:  rec.LatMS,
			Status: statusLabel(rec.StatusCode),
		})
		if rec.Time.After(metricStart) {
			sec := rec.Time.Truncate(time.Second).Unix()
			addBucket(overall, sec, rec)
			if perRoute[rec.Alias] == nil {
				perRoute[rec.Alias] = map[int64]*bucket{}
			}
			addBucket(perRoute[rec.Alias], sec, rec)
		}
		if rec.Time.After(provStart) {
			if providerWindow[rec.Provider] == nil {
				providerWindow[rec.Provider] = &bucket{}
			}
			providerWindow[rec.Provider].add(rec)
		}
	}
	return overall, perRoute, providerWindow
}

type bucket struct {
	lats []int
	errs int
}

func (b *bucket) add(rec RequestRecord) {
	b.lats = append(b.lats, rec.LatMS)
	if rec.StatusCode >= 400 {
		b.errs++
	}
}

func (b *bucket) errPct() float64 {
	if len(b.lats) == 0 {
		return 0
	}
	return float64(b.errs) * 100 / float64(len(b.lats))
}

func addBucket(m map[int64]*bucket, sec int64, rec RequestRecord) {
	if m[sec] == nil {
		m[sec] = &bucket{}
	}
	m[sec].add(rec)
}

func bucketsToSamples(m map[int64]*bucket) []MetricSample {
	out := make([]MetricSample, 0, len(m))
	for sec, b := range m {
		out = append(out, MetricSample{
			Time:   time.Unix(sec, 0).UTC(),
			ReqS:   float64(len(b.lats)),
			P50MS:  float64(median(b.lats)),
			ErrPct: b.errPct(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out
}

func median(values []int) int {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	return sorted[len(sorted)/2]
}

func statusLabel(code int) string {
	if code >= 400 {
		return "error"
	}
	return "ok"
}
