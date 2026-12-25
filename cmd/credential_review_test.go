// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ansy/oca/internal/credentials"
	"ansy/oca/internal/router"
)

type putBackend struct{ value []byte }

func (*putBackend) Probe(context.Context) error { return nil }
func (b *putBackend) Create(_ context.Context, _ string, value []byte) error {
	b.value = append([]byte(nil), value...)
	return nil
}
func (b *putBackend) Read(context.Context, string) ([]byte, error) { return b.value, nil }
func (*putBackend) Delete(context.Context, string) error           { return nil }

func TestCredentialPutNormalizesOnlyOneLineEnding(t *testing.T) {
	for _, tt := range []struct{ name, input, want string }{
		{"LF", " secret \n", " secret "}, {"CRLF", "secret\r\n", "secret"},
		{"binary", "\x00secret\r", "\x00secret\r"}, {"one newline", "secret\n\n", "secret\n"},
		{"size limit", strings.Repeat("s", credentials.MaxBytes) + "\r\n", strings.Repeat("s", credentials.MaxBytes)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := &putBackend{}
			store := &credentials.Store{Root: t.TempDir(), Backend: backend}
			command := newCredentialPutCommand(func() *credentials.Store { return store })
			command.SetIn(strings.NewReader(tt.input))
			var output bytes.Buffer
			command.SetOut(&output)
			command.SetArgs([]string{"--resource", "test"})
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			if string(backend.value) != tt.want {
				t.Fatal("input bytes changed unexpectedly")
			}
			var result map[string]string
			if err := json.Unmarshal(output.Bytes(), &result); err != nil || !credentials.ValidReference(result["reference"]) {
				t.Fatal("missing reference", err)
			}
		})
	}
}

func TestCredentialPutRequiresResourceBeforeReading(t *testing.T) {
	command := newCredentialPutCommand(func() *credentials.Store { t.Fatal("store should not be used"); return nil })
	command.SetArgs(nil)
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	if err := command.Execute(); err == nil || !strings.Contains(err.Error(), "resource") {
		t.Fatal(err)
	}
}

func TestProviderReferenceStatusAndLabel(t *testing.T) {
	t.Setenv("NOCA_CREDENTIAL_ROOT", t.TempDir())
	ref := "ncu1:" + strings.Repeat("a", 32) + ":provider:" + strings.Repeat("b", 64) + ":" + strings.Repeat("c", 32)
	p := router.Provider{Type: "openai", APIKeyRef: ref}
	result := newProviderListJSON(router.Config{Providers: map[string]router.Provider{"test": p}})
	if result.Providers[0].KeyLabel != ref || result.Providers[0].Status != "missing" {
		t.Fatalf("reference status: %+v", result)
	}
	p.APIKeyEnv = "CONFLICT"
	if providerJSONStatus(p) != "error" {
		t.Fatal("conflict hidden")
	}
}
