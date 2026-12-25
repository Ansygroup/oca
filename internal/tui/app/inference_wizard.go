// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"os"
	"strings"

	"ansy/oca/internal/router"
	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

const (
	createNewProviderLabel = "+ create new provider"
	customModelLabel       = "custom…"

	// routerSetupWizardCmdID is a sentinel command id (not a CLI command) used
	// to open the router setup wizard from the simple-mode command tree.
	routerSetupWizardCmdID = "ui.router.setup.wizard"
)

// routeSetupper is the slice of the runtime the wizard needs to submit a
// route. Both *state.Runtime and the inference tab's runtime satisfy it.
type routeSetupper interface {
	SetupRoute(p *state.NewProvider, alias string, provider state.ProviderKind, model, capability string, timeoutSec int)
}

func defaultKeyEnv(providerType string) string {
	switch providerType {
	case "nvidia":
		return "NVIDIA_API_KEY"
	case "nvcf":
		return "NVCF_API_KEY"
	case "openai":
		return "OPENAI_API_KEY"
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	default:
		return ""
	}
}

func defaultBaseURLHint(providerType string) string {
	switch providerType {
	case "nvidia", "openai", "anthropic":
		return "optional · default " + router.DefaultBaseURL(providerType)
	default:
		return "optional for hosted providers"
	}
}

func modelPresets(providerType, capability string) []string {
	if capability == "parser" {
		return []string{"omni-parser"}
	}
	switch providerType {
	case "nvidia":
		return []string{"minimaxai/minimax-m3.1-flash"}
	case "openai":
		return []string{"gpt-4o", "gpt-4o-mini"}
	case "anthropic":
		return []string{"claude-3-5-sonnet-latest"}
	default:
		return nil
	}
}

func defaultAlias(capability string) string {
	if capability == "parser" {
		return "noca/parser"
	}
	return "noca/general"
}

func defaultTimeout(capability string) string {
	if capability == "parser" {
		return "30"
	}
	return "60"
}

// providerTypesForCapability lists which provider types are valid for a route
// capability. chat may use any hosted/local type; parser uses nvcf.
func providerTypesForCapability(capability string) map[string]bool {
	if capability == "parser" {
		return map[string]bool{"nvcf": true}
	}
	return map[string]bool{"nvidia": true, "openai": true, "anthropic": true, "local": true}
}

// existingProviderNames returns the names of snapshot providers compatible with
// the chosen capability.
func existingProviderNames(snap state.Snapshot, capability string) []string {
	allowed := providerTypesForCapability(capability)
	out := make([]string, 0, len(snap.Providers))
	for _, p := range snap.Providers {
		if allowed[p.Type] || p.Type == "" {
			out = append(out, p.Name)
		}
	}
	return out
}

// resolvedProviderType returns the provider type for model presets, from the
// new-provider type when creating, or the existing provider's type otherwise.
func resolvedProviderType(snap state.Snapshot, vals map[string]string) string {
	if vals["provider_source"] == createNewProviderLabel {
		if vals["capability"] == "parser" {
			return "nvcf"
		}
		if t := strings.TrimSpace(vals["provider_type"]); t != "" {
			return t
		}
		return "nvidia"
	}
	for _, p := range snap.Providers {
		if p.Name == vals["provider_source"] {
			return p.Type
		}
	}
	return "nvidia"
}

// buildRouterSetupWizard constructs the router setup wizard from a snapshot. It
// is screen-agnostic so both the inference tab and simple mode share one flow.
func buildRouterSetupWizard(snap state.Snapshot) ui.Wizard {
	return ui.NewWizard("Router Setup", []ui.WizardStep{
		routerCapabilityStep(),
		routerProviderSourceStep(snap),
		routerNewProviderStep(),
		routerModelStep(snap),
		routerRouteStep(snap),
		routerReviewStep(snap),
	})
}

func routerCapabilityStep() ui.WizardStep {
	return ui.WizardStep{ID: "capability", Title: "Capability", Fields: []ui.Field{
		{Label: "Capability", Key: "capability", Required: true, Initial: "chat", Options: []string{"chat", "parser"}},
	}}
}

func routerProviderSourceStep(snap state.Snapshot) ui.WizardStep {
	return ui.WizardStep{ID: "provider_source", Title: "Provider", DynamicFields: func(v map[string]string) []ui.Field {
		options := append(existingProviderNames(snap, v["capability"]), createNewProviderLabel)
		return []ui.Field{{Label: "Use provider", Key: "provider_source", Required: true, Initial: options[0], Options: options}}
	}}
}

func routerNewProviderStep() ui.WizardStep {
	return ui.WizardStep{
		ID: "provider_new", Title: "New Provider", Visible: isCreatingNewProvider,
		DynamicFields: routerNewProviderFields, Validate: validateRouterNewProvider, Note: routerProviderKeyNote,
	}
}

func isCreatingNewProvider(values map[string]string) bool {
	return values["provider_source"] == createNewProviderLabel
}

func routerNewProviderFields(values map[string]string) []ui.Field {
	if values["capability"] == "parser" {
		return []ui.Field{
			{Label: "Name", Key: "provider_name", Required: true, Initial: "nvcf-parser"},
			{Label: "Type", Key: "provider_type", Required: true, Initial: "nvcf", Options: []string{"nvcf"}},
			{Label: "Base URL (full NVCF function URL)", Key: "base_url", Required: true, Placeholder: "https://api.nvcf.nvidia.com/v2/nvcf/pexec/functions/…"},
			{Label: "Key env var", Key: "key", Required: true, Initial: defaultKeyEnv("nvcf")},
		}
	}
	providerType := strings.TrimSpace(values["provider_type"])
	if providerType == "" {
		providerType = "nvidia"
	}
	return []ui.Field{
		{Label: "Name", Key: "provider_name", Required: true, Initial: "nvidia-prod"},
		{Label: "Type", Key: "provider_type", Required: true, Initial: providerType, Options: []string{"nvidia", "openai", "anthropic", "local"}},
		{Label: "Base URL", Key: "base_url", Placeholder: defaultBaseURLHint(providerType)},
		{Label: "Key env var", Key: "key", Initial: defaultKeyEnv(providerType)},
	}
}

func validateRouterNewProvider(values map[string]string) error {
	if values["capability"] == "parser" && strings.TrimSpace(values["base_url"]) == "" {
		return fmt.Errorf("parser providers require the full NVCF function URL as Base URL")
	}
	if values["provider_type"] == "local" && strings.TrimSpace(values["base_url"]) == "" {
		return fmt.Errorf("local providers require a Base URL")
	}
	return nil
}

func routerProviderKeyNote(values map[string]string) (string, ui.Tone) {
	env := strings.TrimSpace(values["key"])
	if env == "" {
		return "", ui.ToneMuted
	}
	if os.Getenv(env) != "" {
		return "✓ " + env + " is set in this process", ui.ToneSuccess
	}
	return "⚠ " + env + " not set in this process — export it before starting the router", ui.ToneWarning
}

func routerModelStep(snap state.Snapshot) ui.WizardStep {
	return ui.WizardStep{ID: "model", Title: "Model", DynamicFields: func(v map[string]string) []ui.Field {
		presets := append(modelPresets(resolvedProviderType(snap, v), v["capability"]), customModelLabel)
		return []ui.Field{
			{Label: "Model", Key: "model", Required: true, Initial: presets[0], Options: presets},
			{Label: "Custom model (if 'custom…')", Key: "model_custom", Placeholder: "provider-side model id"},
		}
	}, Validate: func(v map[string]string) error {
		if v["model"] == customModelLabel && strings.TrimSpace(v["model_custom"]) == "" {
			return fmt.Errorf("enter a custom model id, or pick a preset")
		}
		return nil
	}}
}

func routerRouteStep(snap state.Snapshot) ui.WizardStep {
	return ui.WizardStep{ID: "route", Title: "Route", DynamicFields: func(v map[string]string) []ui.Field {
		return []ui.Field{
			{Label: "Alias", Key: "alias", Required: true, Initial: defaultAlias(v["capability"]), Placeholder: "noca/…"},
			{Label: "Timeout seconds", Key: "timeout", Required: true, Initial: defaultTimeout(v["capability"])},
		}
	}, Validate: func(v map[string]string) error { return validateRouterRoute(snap, v) }}
}

func validateRouterRoute(snap state.Snapshot, values map[string]string) error {
	if _, err := parseTimeout(values["timeout"]); err != nil {
		return err
	}
	if strings.TrimSpace(values["alias"]) == "" {
		return fmt.Errorf("alias is required")
	}
	for _, route := range snap.Routes {
		if route.Alias == strings.TrimSpace(values["alias"]) {
			return fmt.Errorf("alias %q already exists", values["alias"])
		}
	}
	return nil
}

func routerReviewStep(snap state.Snapshot) ui.WizardStep {
	return ui.WizardStep{ID: "review", Title: "Review", Note: func(v map[string]string) (string, ui.Tone) {
		provider := v["provider_source"]
		if provider == createNewProviderLabel {
			provider = v["provider_name"] + " (new " + resolvedProviderType(snap, v) + ")"
		}
		model := v["model"]
		if model == customModelLabel {
			model = v["model_custom"]
		}
		return fmt.Sprintf("Create route %s → %s · model %s · capability %s · timeout %ss",
			v["alias"], provider, model, v["capability"], v["timeout"]), ui.ToneText
	}}
}

// submitRouterSetupWizard creates the route described by the wizard values and
// returns the toast text to surface. On a timeout parse error it returns the
// error string and does not call SetupRoute.
func submitRouterSetupWizard(rt routeSetupper, vals map[string]string) string {
	capability := strings.TrimSpace(vals["capability"])
	if capability == "" {
		capability = "chat"
	}

	providerName := strings.TrimSpace(vals["provider_source"])
	var np *state.NewProvider
	if vals["provider_source"] == createNewProviderLabel {
		providerName = strings.TrimSpace(vals["provider_name"])
		np = &state.NewProvider{
			Name:      providerName,
			Type:      strings.TrimSpace(vals["provider_type"]),
			BaseURL:   strings.TrimSpace(vals["base_url"]),
			APIKeyEnv: strings.TrimSpace(vals["key"]),
		}
	}

	model := strings.TrimSpace(vals["model"])
	if model == customModelLabel {
		model = strings.TrimSpace(vals["model_custom"])
	}

	timeout, err := parseTimeout(vals["timeout"])
	if err != nil {
		return err.Error()
	}

	rt.SetupRoute(np, strings.TrimSpace(vals["alias"]), state.ProviderKind(providerName), model, capability, timeout)
	return "router setup requested"
}

// buildSetupWizard / submitWizard keep the inference tab's existing API as thin
// wrappers over the shared, screen-agnostic functions.
func (m inferenceScreen) buildSetupWizard() ui.Wizard { return buildRouterSetupWizard(m.snap) }

func (m *inferenceScreen) submitWizard(vals map[string]string) {
	m.setToast(submitRouterSetupWizard(m.runtime, vals))
}
