// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxcfg

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestRewriteModelProfilesAPIVariants(t *testing.T) {
	for _, provider := range []string{"openai", "anthropic", "nvidia"} {
		for _, api := range []string{"", "chat", "responses", "messages"} {
			t.Run(provider+"/"+api, func(t *testing.T) {
				checkProfileAPIVariant(t, provider, api)
			})
		}
	}
}

func checkProfileAPIVariant(t *testing.T, provider, api string) {
	t.Helper()
	data := "[models.default]\nmodel='alias'\nbase_url='http://host.openshell.internal:8090/v1'\n"
	if api != "" {
		data += fmt.Sprintf("api=%q\n", api)
	}
	profiles := map[string]string{"alias": provider + ":backend"}
	got, err := RewriteModelProfiles([]byte(data), profiles)
	invalid := api == "messages" || (provider == "anthropic" && api == "responses")
	if invalid {
		if err == nil || got != nil {
			t.Fatal("invalid API was not rejected atomically", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := toml.Unmarshal(got, &parsed); err != nil {
		t.Fatal(err)
	}
	model := parsed["models"].(map[string]any)["default"].(map[string]any)
	if (api == "" && model["api"] != nil) || (api != "" && model["api"] != api) {
		t.Fatalf("API changed: %v", model)
	}
	// A route changed to Anthropic must revalidate even an existing profile.
	profiles["alias"] = "anthropic:claude-sonnet-5-5"
	_, err = RewriteModelProfiles(got, profiles)
	if (err != nil) != (api == "responses") {
		t.Fatal("route switch validation failed", err)
	}
}

func TestRewriteModelProfiles(t *testing.T) {
	original := `# user settings
[models.default]
model = "router/default"
base_url = "http://host.openshell.internal:8090/v1"
max_output_tokens = 20000
profile_model = "old"
[models.terminal_use]
model = "router/terminal"
base_url = "http://host.openshell.internal:8090/v1/"
[models.computer_use]
model = "direct"
base_url = "https://example.com/v1"
profile_model = "explicit"
[services]
base_host = "target"
`
	profiles := map[string]string{"router/default": "openai:gpt-6-luna", "router/terminal": "anthropic:claude-sonnet-5-5"}
	got, err := RewriteModelProfiles([]byte(original), profiles)
	if err != nil {
		t.Fatal(err)
	}
	var before, after map[string]any
	if err := toml.Unmarshal([]byte(original), &before); err != nil {
		t.Fatal(err)
	}
	if err := toml.Unmarshal(got, &after); err != nil {
		t.Fatal(err)
	}
	models := after["models"].(map[string]any)
	for name, want := range map[string]string{"default": profiles["router/default"], "terminal_use": profiles["router/terminal"], "computer_use": "explicit"} {
		if models[name].(map[string]any)["profile_model"] != want {
			t.Fatalf("unexpected profile for %s: %v", name, models[name])
		}
	}
	for _, name := range []string{"default", "terminal_use"} {
		before["models"].(map[string]any)[name].(map[string]any)["profile_model"] = models[name].(map[string]any)["profile_model"]
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("unrelated config values changed")
	}
	again, err := RewriteModelProfiles(got, profiles)
	if err != nil || string(again) != string(got) {
		t.Fatal("sync is not idempotent", err)
	}
	profiles["router/default"] = "nvidia:nvidia/nvidia/nemotron-3.5-super-vl"
	refreshed, err := RewriteModelProfiles(got, profiles)
	if err != nil || !strings.Contains(string(refreshed), profiles["router/default"]) {
		t.Fatal("stale route profile", err)
	}
}

func TestRewriteModelProfilesRejectsMissingRouteAndInvalidTOML(t *testing.T) {
	for _, data := range []string{"[broken", `[models.default]
model="missing"
base_url="http://host.openshell.internal:8090/v1"`} {
		if _, err := RewriteModelProfiles([]byte(data), map[string]string{}); err == nil {
			t.Fatal("expected config error")
		}
	}
	direct := []byte("# preserved\n[models.default]\nmodel='direct'\nbase_url='https://api.example/v1'\n")
	got, err := RewriteModelProfiles(direct, map[string]string{})
	if err != nil || string(got) != string(direct) {
		t.Fatal("direct endpoint was changed", err)
	}
}

func TestProfileEditsPreserveSource(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"replace with comment", "# keep\n[models.default] # header\nmodel='alias'\nbase_url='http://host.openshell.internal:8090/v1'\nprofile_model  = 'old' # keep this\n", "# keep\n[models.default] # header\nmodel='alias'\nbase_url='http://host.openshell.internal:8090/v1'\nprofile_model  = 'openai:new' # keep this\n"},
		{"insert and preserve CRLF", "# keep\r\n[models.default]\r\n  model = 'alias' # alias\r\nbase_url='http://host.openshell.internal:8090/v1'", "# keep\r\n[models.default]\r\n  profile_model = 'openai:new'\r\n  model = 'alias' # alias\r\nbase_url='http://host.openshell.internal:8090/v1'"},
		{"dotted quoted keys", "models.\"default\".model = 'alias'\nmodels.default.base_url = 'http://host.openshell.internal:8090/v1'\n", "models.\"default\".profile_model = 'openai:new'\nmodels.\"default\".model = 'alias'\nmodels.default.base_url = 'http://host.openshell.internal:8090/v1'\n"},
		{"inline nested", "models = { default = { model='alias', base_url='http://host.openshell.internal:8090/v1' } } # keep\n", "models = { default = { profile_model = 'openai:new', model='alias', base_url='http://host.openshell.internal:8090/v1' } } # keep\n"},
		{"inline replacement", "[models]\ndefault = { model='alias', profile_model='old', base_url='http://host.openshell.internal:8090/v1' }\n", "[models]\ndefault = { model='alias', profile_model='openai:new', base_url='http://host.openshell.internal:8090/v1' }\n"},
		{"multiline profile", "[models.default]\nmodel='alias'\nbase_url='http://host.openshell.internal:8090/v1'\nprofile_model=\"\"\"old\nprofile\"\"\" # keep\n", "[models.default]\nmodel='alias'\nbase_url='http://host.openshell.internal:8090/v1'\nprofile_model='openai:new' # keep\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RewriteModelProfiles([]byte(tc.source), map[string]string{"alias": "openai:new"})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			var parsed map[string]any
			if err := toml.Unmarshal(got, &parsed); err != nil {
				t.Fatal(err)
			}
			again, err := RewriteModelProfiles(got, map[string]string{"alias": "openai:new"})
			if err != nil || string(again) != string(got) {
				t.Fatal("not idempotent", err)
			}
		})
	}
}
