// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"net"
	"os"
	"strings"
	"testing"
)

func TestLocalAddressFallback(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ips       []string
		want      string
		errorText string
	}{
		{"single", []string{"127.0.0.1", "169.254.1.1", "::1", "fe80::1", "192.168.1.42"}, "192.168.1.42", ""},
		{"duplicate", []string{"10.0.0.2", "10.0.0.2"}, "10.0.0.2", ""},
		{"ambiguous", []string{"10.0.0.2", "192.168.1.42"}, "", "multiple local addresses"},
		{"offline", []string{"127.0.0.1", "0.0.0.0", "224.0.0.1"}, "", "no usable local IPv4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ips []net.IP
			for _, raw := range tc.ips {
				ips = append(ips, net.ParseIP(raw))
			}
			got, err := selectLocalInterfaceAddress(ips)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			assertLocalAddressError(t, err, tc.errorText)
		})
	}
}

func TestLocalAddressLiveDetection(t *testing.T) {
	if os.Getenv("NOCA_TEST_LOCAL_ADDRESS") != "1" {
		t.Skip("opt-in host network detection")
	}
	address, err := detectLocalServiceAddress()
	if err != nil {
		t.Fatal(err)
	}
	if !isLocalServiceIPv4(net.ParseIP(address)) {
		t.Fatalf("invalid detected address %q", address)
	}
	t.Logf("Detected local service address: %s", address)
}

func assertLocalAddressError(t *testing.T, err error, expected string) {
	t.Helper()
	if expected == "" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), expected) {
		t.Fatalf("unexpected error: %v", err)
	}
}
