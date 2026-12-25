// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"time"
)

func (b *CLIBackend) routerSnapshot(ctx context.Context) (LifecycleSnapshot, error) {
	var status cliRouterStatus
	if err := b.runCLIJSON(ctx, nil, &status, "router", "status"); err != nil {
		return LifecycleSnapshot{}, err
	}
	var providerResp cliRouterProviderListResponse
	if err := b.runCLIJSON(ctx, nil, &providerResp, "router", "provider", "list"); err != nil {
		return LifecycleSnapshot{}, err
	}
	var routeResp cliRouterRouteListResponse
	if err := b.runCLIJSON(ctx, nil, &routeResp, "router", "route", "list"); err != nil {
		return LifecycleSnapshot{}, err
	}

	snap := LifecycleSnapshot{
		Providers:    make([]Provider, 0, len(providerResp.Providers)),
		Routes:       make([]Route, 0, len(routeResp.Routes)),
		Metrics:      routerMetricsToState(status.Metrics),
		RouteMetrics: routerRouteMetricsToState(status.RouteMetrics),
		Recent:       routerRecentToState(status.Recent),
		Router:       routerStatusLabel(status),
		AuthStatus:   authStatus(providerResp.Providers),
	}
	for _, provider := range providerResp.Providers {
		stats := status.ProviderStats[provider.Name]
		snap.Providers = append(snap.Providers, Provider{
			ID:        ProviderKind(provider.Name),
			Name:      provider.Name,
			Type:      provider.Type,
			Endpoint:  firstNonEmpty(provider.Endpoint, "-"),
			KeyLabel:  firstNonEmpty(provider.KeyLabel, "-"),
			Status:    firstNonEmpty(provider.Status, "unknown"),
			Models:    append([]string{}, provider.Models...),
			P50ms:     int(stats.P50MS + 0.5),
			ReqPerSec: stats.ReqS,
			ErrRate:   stats.ErrPct,
		})
	}
	for _, route := range routeResp.Routes {
		snap.Routes = append(snap.Routes, Route{
			Alias:      route.Alias,
			ProviderID: ProviderKind(route.Provider),
			Model:      route.Model,
			Capability: route.Capability,
			TimeoutSec: route.Timeout,
		})
	}
	return snap, nil
}

type cliRouterStatus struct {
	Healthy       bool                              `json:"healthy"`
	PID           int                               `json:"pid"`
	ListenAddr    string                            `json:"listen"`
	RouteCount    int                               `json:"routes"`
	Providers     int                               `json:"providers"`
	Uptime        string                            `json:"uptime"`
	Metrics       []cliRouterMetric                 `json:"metrics"`
	Recent        []cliRouterRecentRequest          `json:"recent"`
	ProviderStats map[string]cliRouterProviderStats `json:"provider_stats"`
	RouteMetrics  map[string][]cliRouterMetric      `json:"route_metrics"`
}

type cliRouterProviderListResponse struct {
	Providers []cliRouterProvider `json:"providers"`
}

type cliRouterProvider struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Endpoint string   `json:"endpoint"`
	KeyLabel string   `json:"key_label"`
	Status   string   `json:"status"`
	Models   []string `json:"models"`
}

type cliRouterRouteListResponse struct {
	Routes []cliRouterRoute `json:"routes"`
}

type cliRouterRoute struct {
	Alias      string `json:"alias"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Capability string `json:"capability"`
	Timeout    int    `json:"timeout"`
}

type cliRouterMetric struct {
	Time   time.Time `json:"time"`
	ReqS   float64   `json:"req_s"`
	P50MS  float64   `json:"p50_ms"`
	ErrPct float64   `json:"err_pct"`
}

type cliRouterRecentRequest struct {
	Time   time.Time `json:"time"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Alias  string    `json:"alias"`
	Model  string    `json:"model"`
	LatMS  int       `json:"lat_ms"`
	Status string    `json:"status"`
}

type cliRouterProviderStats struct {
	ReqS   float64 `json:"req_s"`
	P50MS  float64 `json:"p50_ms"`
	ErrPct float64 `json:"err_pct"`
}

func routerStatusLabel(status cliRouterStatus) string {
	if status.Healthy {
		return "running"
	}
	return "stopped"
}

func authStatus(providers []cliRouterProvider) string {
	if len(providers) == 0 {
		return "not configured"
	}
	for _, provider := range providers {
		if provider.Status == "missing" {
			return "missing key"
		}
	}
	return "ok"
}

func routerMetricsToState(metrics []cliRouterMetric) []InferenceMetric {
	if len(metrics) == 0 {
		return nil
	}
	out := make([]InferenceMetric, 0, len(metrics))
	for _, metric := range metrics {
		out = append(out, InferenceMetric{
			Time: metric.Time,
			ReqS: metric.ReqS,
			P50:  metric.P50MS,
			Err:  metric.ErrPct,
		})
	}
	return out
}

func routerRouteMetricsToState(metrics map[string][]cliRouterMetric) map[string][]InferenceMetric {
	if len(metrics) == 0 {
		return nil
	}
	out := make(map[string][]InferenceMetric, len(metrics))
	for alias, samples := range metrics {
		out[alias] = routerMetricsToState(samples)
	}
	return out
}

func routerRecentToState(recent []cliRouterRecentRequest) []RecentRequest {
	if len(recent) == 0 {
		return nil
	}
	out := make([]RecentRequest, 0, len(recent))
	for _, req := range recent {
		out = append(out, RecentRequest(req))
	}
	return out
}
