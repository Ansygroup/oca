// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package localmcp

import (
	"reflect"
	"strings"
	"testing"
)

func TestNetworkEndpointsSupportsGenericAndStdioServers(t *testing.T) {
	reg := Registry{Servers: map[string]RegistryServer{
		"docs":    {URL: "https://docs.example/mcp"},
		"weather": {URL: "http://weather.example:8092/sse"},
		"math":    {Command: "python", Args: []string{"math.py"}},
		"ipv6":    {URL: "http://[2001:db8::1]/mcp"},
	}}
	got, err := NetworkEndpoints(reg)
	if err != nil {
		t.Fatal(err)
	}
	want := []NetworkEndpoint{{Name: "docs", Host: "docs.example", Port: 443},
		{Name: "ipv6", Host: "2001:db8::1", Port: 80}, {Name: "weather", Host: "weather.example", Port: 8092}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v != %#v", got, want)
	}
}

func TestNetworkEndpointsIncludesHTTPServersWithWhitespaceCommands(t *testing.T) {
	for name, command := range map[string]string{
		"empty": "", "spaces": "   ", "tabs_and_newlines": "\t\r\n", "unicode_whitespace": "\u00a0\u2003",
	} {
		t.Run(name, func(t *testing.T) {
			reg := Registry{Servers: map[string]RegistryServer{
				"docs": {URL: "https://docs.example:9443/mcp", Command: command},
				"math": {Command: "python3", Args: []string{"math.py"}},
			}}
			got, err := NetworkEndpoints(reg)
			want := []NetworkEndpoint{{Name: "docs", Host: "docs.example", Port: 9443}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("HTTP endpoints = %#v, error = %v; want %#v", got, err, want)
			}
		})
	}
}

func TestNetworkEndpointsServerNamesDoNotSelectTransports(t *testing.T) {
	for _, name := range []string{"custom_api", "documents", "issue_tracker", "tool_client"} {
		t.Run(name, func(t *testing.T) {
			got, err := NetworkEndpoints(Registry{Servers: map[string]RegistryServer{
				name: {URL: "https://arbitrary.example:9443/custom/mcp"},
			}})
			want := []NetworkEndpoint{{Name: name, Host: "arbitrary.example", Port: 9443}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("HTTP endpoints = %#v, error = %v", got, err)
			}
			got, err = NetworkEndpoints(Registry{Servers: map[string]RegistryServer{
				name: {Command: "python3", Args: []string{"server.py"}},
			}})
			if err != nil || len(got) != 0 {
				t.Fatalf("stdio endpoints = %#v, error = %v", got, err)
			}
		})
	}
}

func TestNetworkEndpointsRejectsInvalidRegistrations(t *testing.T) {
	for _, server := range []RegistryServer{
		{},
		{URL: "ftp://example.com/mcp"},
		{URL: "https://example.com:0/mcp"},
		{URL: "https://example.com:65536/mcp"},
		{URL: "https://example.com/mcp?token=secret-token"},
		{URL: "https://example.com/mcp#secret-token"},
		{URL: "https://user:secret-token@example.com/mcp"},
		{URL: "https://example.com/mcp", Command: "python3"},
		{URL: "https://example.com/mcp", Args: []string{"server.py"}},
		{Command: "python3", HeadersEnv: map[string]string{"Authorization": "TOKEN"}},
		{URL: "https://example.com/mcp", HeadersEnv: map[string]string{"X-Token": "secret-token"}},
	} {
		_, err := NetworkEndpoints(Registry{Servers: map[string]RegistryServer{"custom": server}})
		if err == nil {
			t.Fatalf("accepted invalid server: %#v", server)
		}
		if strings.Contains(err.Error(), "secret-token") {
			t.Fatal("validation error exposed a credential")
		}
	}
}

func TestOAuthMetadataValidation(t *testing.T) {
	server := RegistryServer{URL: "https://documents.example/mcp", Summary: "Read documents", OAuth: &OAuthConfig{ClientID: "approved-client", Scopes: []string{"documents.read"}}}
	if err := ValidateServer("documents", server); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []RegistryServer{
		{Command: "python", OAuth: &OAuthConfig{}},
		{URL: "http://identity.example/mcp", OAuth: &OAuthConfig{}},
		{URL: server.URL, OAuth: &OAuthConfig{CallbackPort: 65536}},
		{URL: server.URL, OAuth: &OAuthConfig{CallbackHost: "0.0.0.0"}},
		{URL: server.URL, OAuth: &OAuthConfig{CallbackHost: "identity.example"}},
		{URL: server.URL, OAuth: &OAuthConfig{Scopes: []string{"read write"}}},
		{URL: server.URL, OAuth: &OAuthConfig{}, HeadersEnv: map[string]string{"authorization": "TOKEN"}},
	} {
		if err := ValidateServer("documents", invalid); err == nil {
			t.Fatal("accepted invalid OAuth registration")
		}
	}
}
