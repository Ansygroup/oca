// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxcfg

import (
	"strings"
	"testing"
)

func TestRepairManagedURLsPreservesDirectEndpointsAndFormatting(t *testing.T) {
	input := `# keep comment
models.default = { model = "noca/general", base_url = 'https://host.openshell.internal:1234/wrong' }
[models.direct]
base_url = "https://api.example.com/v1"
[parser]
base_url = "http://host.openshell.internal:1234/v1"
[unrelated]
base_url = "http://host.openshell.internal:4567/other"
[model_providers.noca_proxy]
base_url = "http://host.openshell.internal:1234/v1"
`
	want := strings.Replace(input, "'https://host.openshell.internal:1234/wrong'", `"http://host.openshell.internal:8090/v1"`, 1)
	want = strings.Replace(want, `"http://host.openshell.internal:1234/v1"`, `"http://host.openshell.internal:8090/v1/completions"`, 1)
	want = strings.Replace(want, `"http://host.openshell.internal:1234/v1"`, `"http://host.openshell.internal:8090/v1"`, 1)
	got, err := RewriteManagedInferenceURLs([]byte(input))
	if err != nil || string(got) != want {
		t.Fatalf("repair = %s, %v; want %s", got, err, want)
	}
	again, err := RewriteManagedInferenceURLs(got)
	if err != nil || string(again) != string(got) {
		t.Fatalf("repair not idempotent: %s, %v", again, err)
	}
}

func TestRepairManagedURLsRejectsInvalidTOML(t *testing.T) {
	if _, err := RewriteManagedInferenceURLs([]byte("[models\n")); err == nil {
		t.Fatal("invalid configuration accepted")
	}
}
