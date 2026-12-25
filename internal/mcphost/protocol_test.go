// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"os"
	"testing"

	"ansy/oca/internal/localmcp"
	"ansy/oca/internal/relay"
	"go.yaml.in/yaml/v3"
)

func pythonVectors(t *testing.T) value {
	t.Helper()
	data, err := os.ReadFile("testdata/python-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := relay.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return relay.Object(v)
}

func TestPythonRegistrationFingerprints(t *testing.T) {
	fixture := pythonVectors(t)
	for _, item := range relay.Array(fixture["registrations"]) {
		v := relay.Object(item)
		raw, _ := relay.Canonical(v["server"])
		var server localmcp.RegistryServer
		if err := yaml.Unmarshal(raw, &server); err != nil {
			t.Fatal(err)
		}
		if got := fingerprint(server); got != v["fingerprint"] {
			t.Fatalf("registration fingerprint mismatch: got %s want %s", got, v["fingerprint"])
		}
	}
}
