// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"fmt"
	"os"
	"strings"

	"ansy/oca/internal/credentials"
)

var defaultBaseURLs = map[string]string{
	"nvidia":    "https://integrate.api.nvidia.com",
	"nvcf":      "https://api.nvcf.nvidia.com",
	"openai":    "https://api.openai.com",
	"anthropic": "https://api.anthropic.com",
}

func DefaultBaseURL(providerType string) string {
	return defaultBaseURLs[providerType]
}

func ResolveBaseURL(p Provider) (string, error) {
	if p.BaseURL != "" {
		return p.BaseURL, nil
	}
	base := DefaultBaseURL(p.Type)
	if base == "" {
		if p.Type == "local" {
			return "", fmt.Errorf("provider type \"local\" requires an explicit base_url")
		}
		return "", fmt.Errorf("no default base URL for provider type %q and no base_url configured", p.Type)
	}
	return base, nil
}

var readProviderCredential = func(ctx context.Context, ref string) ([]byte, error) {
	return credentials.Default().Read(ctx, ref)
}

func ResolveAPIKey(p Provider) (string, error) {
	return resolveAPIKey(context.Background(), p)
}

func resolveAPIKey(ctx context.Context, p Provider) (string, error) {
	if p.APIKeyRef != "" {
		if p.APIKeyEnv != "" {
			return "", credentials.ErrConflict
		}
		if p.credentialLoaded {
			return p.resolvedAPIKey, nil
		}
		value, err := readProviderCredential(ctx, p.APIKeyRef)
		if err == nil && strings.ContainsAny(string(value), "\r\n\x00") {
			return "", credentials.ErrCorrupt
		}
		return string(value), err
	}
	if p.APIKeyEnv == "" {
		return "", nil // no key needed (e.g. local providers)
	}
	key := os.Getenv(p.APIKeyEnv)
	if key == "" {
		return "", &ErrCredentialsMissing{EnvVar: p.APIKeyEnv}
	}
	return key, nil
}

// ErrCredentialsMissing indicates a required API key env var is not set.
type ErrCredentialsMissing struct {
	EnvVar string
}

func (e *ErrCredentialsMissing) Error() string {
	return fmt.Sprintf("environment variable %q is not set", e.EnvVar)
}

// prepareCredentials starts a new snapshot, including explicit key rotation.
func prepareCredentials(cfg Config) (Config, error) {
	providers := make(map[string]Provider, len(cfg.Providers))
	for name, p := range cfg.Providers {
		p.credentialLoaded, p.resolvedAPIKey = false, ""
		providers[name] = p
	}
	cfg.Providers = providers
	return retryCredentials(context.Background(), cfg)
}

// Retry only unresolved references. Successfully loaded values belong to this
// immutable snapshot and are refreshed by explicit configuration reload.
func retryCredentials(ctx context.Context, cfg Config) (Config, error) {
	providers := make(map[string]Provider, len(cfg.Providers))
	var first error
	for name, p := range cfg.Providers {
		if p.APIKeyRef != "" && !p.credentialLoaded {
			key, err := resolveAPIKey(ctx, p)
			if err == nil {
				p.resolvedAPIKey, p.credentialLoaded = key, true
			} else if first == nil {
				first = err
			}
		}
		providers[name] = p
	}
	cfg.Providers = providers
	return cfg, first
}
