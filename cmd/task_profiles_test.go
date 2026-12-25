// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"strings"
	"testing"

	"ansy/oca/internal/config"
)

func TestTaskModelProfilesUseProviderTypesAndCurrentRoutes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	profiles, err := taskModelProfiles()
	if err != nil || profiles != nil {
		t.Fatal("missing router should leave explicit profiles alone", err)
	}
	if err := os.MkdirAll(config.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	data := `providers:
  private-account:
    type: openai
    api_key_env: PRIVATE_SECRET
routes:
  route:
    provider: private-account
    model: gpt-6-luna
    capability: chat
    timeout: 180
`
	if err := os.WriteFile(config.RouterConfigPath(), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	profiles, err = taskModelProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 || profiles["route"] != "openai:gpt-6-luna" {
		t.Fatal(profiles)
	}
}

func TestTaskModelProfilesRejectsInvalidRouterConfig(t *testing.T) {
	for _, tc := range []struct{ name, provider, route string }{
		{"negative timeout", "type: anthropic", "timeout: -1"},
		{"unknown provider type", "type: invalid", "timeout: 180"},
		{"unknown capability", "type: openai", "capability: invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			if err := os.MkdirAll(config.Dir(), 0700); err != nil {
				t.Fatal(err)
			}
			data := "providers:\n  backend:\n    " + tc.provider + "\nroutes:\n  alias:\n    provider: backend\n    model: new-model\n    " + tc.route + "\n"
			if err := os.WriteFile(config.RouterConfigPath(), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			profiles, err := taskModelProfiles()
			if err == nil || profiles != nil || !strings.Contains(err.Error(), "invalid router configuration") {
				t.Fatalf("expected rejected config, got profiles=%v err=%v", profiles, err)
			}
		})
	}
}
