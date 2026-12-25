// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"strings"
	"time"
)

func (s *Runtime) addProviderLive(name, providerType, baseURL, apiKeyEnv string) {
	s.runInferenceOperation(routerProviderCreateOperation(name, providerType, baseURL, apiKeyEnv))
}

func (s *Runtime) updateProviderLive(name, providerType, baseURL, apiKeyEnv string) {
	s.runInferenceOperation(routerProviderUpdateOperation(name, providerType, baseURL, apiKeyEnv))
}

func (s *Runtime) removeProviderLive(name string) {
	s.runInferenceOperation(routerProviderRemoveOperation(name))
}

func (s *Runtime) testProviderLive(name string) {
	s.runInferenceOperation(routerProviderTestOperation(name))
}

func (s *Runtime) addRouteLive(alias string, provider ProviderKind, model, capability string, timeoutSec int) {
	s.runInferenceOperation(routerRouteAddOperation(alias, provider, model, capability, timeoutSec))
}

func (s *Runtime) updateRouteLive(oldAlias, alias string, provider ProviderKind, model, capability string, timeoutSec int) {
	s.runInferenceOperation(routerRouteUpdateOperation(oldAlias, alias, provider, model, capability, timeoutSec))
}

func (s *Runtime) removeRouteLive(alias string) {
	s.runInferenceOperation(routerRouteRemoveOperation(alias))
}

func (s *Runtime) routerActionLive(action string) {
	s.runInferenceOperation(routerActionOperation(action))
}

func (s *Runtime) testRouteLive(alias string) {
	s.runInferenceOperation(routerRouteTestOperation(alias))
}

func (s *Runtime) runInferenceOperation(op Operation) {
	ctx := s.lifecycleContext()
	started := time.Now()
	if _, err := s.runOperation(ctx, op); err != nil {
		s.logOperationError(op, err)
		return
	}
	s.finishOperation(ctx, op, OperationResult{})
	s.recordInferenceOperationTelemetry(op, time.Since(started))
}

func (s *Runtime) recordInferenceOperationTelemetry(op Operation, elapsed time.Duration) {
	if op.ID != "router.route.test" {
		return
	}
	alias := strings.TrimSpace(op.Fields["route"])
	if alias == "" {
		return
	}
	latMS := int(elapsed / time.Millisecond)
	if latMS <= 0 {
		latMS = 1
	}
	at := time.Now().UTC()
	s.enqueueCritical(func() {
		s.recordRouteTestTelemetryLocked(alias, latMS, at)
	})
}

func (s *Runtime) recordRouteTestTelemetryLocked(alias string, latMS int, at time.Time) {
	model := alias
	for _, route := range s.snap.Routes {
		if route.Alias == alias && strings.TrimSpace(route.Model) != "" {
			model = route.Model
			break
		}
	}

	s.snap.Recent = appendRecentInferenceRequest(s.snap.Recent, RecentRequest{
		Time:   at,
		Method: "POST",
		Path:   "/v1/chat/completions",
		Alias:  alias,
		Model:  model,
		LatMS:  latMS,
		Status: "ok",
	})

	sample := InferenceMetric{Time: at.Truncate(time.Second), ReqS: 1, P50: float64(latMS)}
	s.snap.Metrics = appendInferenceMetricSample(s.snap.Metrics, sample)
	if s.snap.RouteMetrics == nil {
		s.snap.RouteMetrics = map[string][]InferenceMetric{}
	}
	s.snap.RouteMetrics[alias] = appendInferenceMetricSample(s.snap.RouteMetrics[alias], sample)
}

func (s *Runtime) upsertRouteLocked(route Route) {
	for i := range s.snap.Routes {
		if s.snap.Routes[i].Alias == route.Alias {
			s.snap.Routes[i] = route
			return
		}
	}
	s.snap.Routes = append(s.snap.Routes, route)
}

func (s *Runtime) removeRouteLocked(alias string) {
	out := s.snap.Routes[:0]
	for _, route := range s.snap.Routes {
		if route.Alias != alias {
			out = append(out, route)
		}
	}
	s.snap.Routes = out
}

// AddProvider registers a new inference provider.
func (s *Runtime) AddProvider(name, providerType, baseURL, apiKeyEnv string) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "provider add")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, fmt.Sprintf("provider add requested name=%s type=%s", name, providerType), nil)
	go s.addProviderLive(name, providerType, baseURL, apiKeyEnv)
}

// UpdateProvider updates an existing inference provider.
func (s *Runtime) UpdateProvider(name, providerType, baseURL, apiKeyEnv string) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "provider update")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, fmt.Sprintf("provider update requested name=%s type=%s", name, providerType), nil)
	go s.updateProviderLive(name, providerType, baseURL, apiKeyEnv)
}

// RemoveProvider removes an inference provider.
func (s *Runtime) RemoveProvider(name string) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "provider remove")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, "provider remove requested name="+name, nil)
	go s.removeProviderLive(name)
}

// TestProvider validates an inference provider config and credentials.
func (s *Runtime) TestProvider(name string) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "provider test")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, "provider test requested name="+name, nil)
	go s.testProviderLive(name)
}

// AddRoute registers a new route alias.
func (s *Runtime) AddRoute(alias string, provider ProviderKind, model, capability string, timeoutSec int) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "route add")
		return
	}
	s.enqueue(func() {
		s.upsertRouteLocked(Route{Alias: alias, ProviderID: provider, Model: model, Capability: capability, TimeoutSec: timeoutSec})
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceInference,
			Msg: fmt.Sprintf("route add requested alias=%s provider=%s model=%s capability=%s timeout=%ds", alias, provider, model, capability, timeoutSec),
		})
	})
	go s.addRouteLive(alias, provider, model, capability, timeoutSec)
}

// SetupRoute atomically configures a route in one goroutine: if p is non-nil it
// creates the provider first and only adds the route on success; otherwise it
// adds the route against an existing provider. Running both steps in the same
// goroutine guarantees the route add can never race the provider create.
func (s *Runtime) SetupRoute(p *NewProvider, alias string, provider ProviderKind, model, capability string, timeoutSec int) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "router setup")
		return
	}
	if p != nil {
		s.appendLogAsync(LogInfo, SourceInference, fmt.Sprintf("provider add requested name=%s type=%s", p.Name, p.Type), nil)
	}
	go s.setupRouteLive(p, alias, provider, model, capability, timeoutSec)
}

func (s *Runtime) setupRouteLive(p *NewProvider, alias string, provider ProviderKind, model, capability string, timeoutSec int) {
	if p != nil {
		ctx := s.lifecycleContext()
		op := routerProviderCreateOperation(p.Name, p.Type, p.BaseURL, p.APIKeyEnv)
		if _, err := s.runOperation(ctx, op); err != nil {
			s.logOperationError(op, err)
			return
		}
		s.finishOperation(ctx, op, OperationResult{})
	}
	s.enqueue(func() {
		s.upsertRouteLocked(Route{Alias: alias, ProviderID: provider, Model: model, Capability: capability, TimeoutSec: timeoutSec})
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceInference,
			Msg: fmt.Sprintf("router setup requested alias=%s provider=%s model=%s capability=%s timeout=%ds", alias, provider, model, capability, timeoutSec),
		})
	})
	s.runInferenceOperation(routerRouteAddOperation(alias, provider, model, capability, timeoutSec))
}

// UpdateRoute updates an existing route alias.
func (s *Runtime) UpdateRoute(oldAlias, alias string, provider ProviderKind, model, capability string, timeoutSec int) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "route update")
		return
	}
	s.enqueue(func() {
		s.removeRouteLocked(oldAlias)
		s.upsertRouteLocked(Route{Alias: alias, ProviderID: provider, Model: model, Capability: capability, TimeoutSec: timeoutSec})
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceInference,
			Msg: fmt.Sprintf("route update requested old_alias=%s alias=%s provider=%s model=%s capability=%s timeout=%ds", oldAlias, alias, provider, model, capability, timeoutSec),
		})
	})
	go s.updateRouteLive(oldAlias, alias, provider, model, capability, timeoutSec)
}

// RemoveRoute removes an existing route alias.
func (s *Runtime) RemoveRoute(alias string) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "route remove")
		return
	}
	s.enqueue(func() {
		s.removeRouteLocked(alias)
		s.appendLogLocked(LogLine{
			Time: time.Now().UTC(), Level: LogInfo, Source: SourceInference,
			Msg: fmt.Sprintf("route remove requested alias=%s", alias),
		})
	})
	go s.removeRouteLive(alias)
}

// StartRouter starts the local model router.
func (s *Runtime) StartRouter() {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "router start")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, "router start requested", nil)
	go s.routerActionLive("start")
}

// StopRouter stops the local model router.
func (s *Runtime) StopRouter() {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "router stop")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, "router stop requested", nil)
	go s.routerActionLive("stop")
}

// RestartRouter restarts the local model router.
func (s *Runtime) RestartRouter() {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "router restart")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, "router restart requested", nil)
	go s.routerActionLive("restart")
}

// TestRoute validates a configured route through the backend.
func (s *Runtime) TestRoute(alias string) {
	if s.backend == nil {
		s.backendUnavailable(SourceInference, "route test")
		return
	}
	s.appendLogAsync(LogInfo, SourceInference, "route test requested alias="+alias, nil)
	go s.testRouteLive(alias)
}
