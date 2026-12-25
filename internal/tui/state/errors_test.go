// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"strings"
	"testing"
)

func TestSummarizeLifecycleErrorPrefersCommandStderrDetail(t *testing.T) {
	err := errors.New("noca --output json vm add --kind byovm --name doc-vm --user test-user --password <redacted> --port 22 --os ubuntu-24.04 --host 192.0.2.10 failed: exit status 1: ssh: handshake failed: unable to authenticate, attempted methods [none password], no supported methods remain")

	got := summarizeLifecycleError(err)

	if strings.Contains(got, "noca --output json vm add") {
		t.Fatalf("summary kept command wrapper instead of stderr detail: %q", got)
	}
	if !strings.Contains(got, "ssh: handshake failed") || !strings.Contains(got, "unable to authenticate") {
		t.Fatalf("summary = %q, want SSH stderr detail", got)
	}
	for _, secret := range []string{"192.0.2.10", "test-user"} {
		if strings.Contains(got, secret) {
			t.Fatalf("summary exposed sensitive detail %q: %q", secret, got)
		}
	}
}

func TestAppendLogRedactsSensitiveTargetDetails(t *testing.T) {
	runtime := NewRuntime()
	runtime.appendLogLocked(LogLine{
		Level:  LogInfo,
		Source: SourceSSH,
		Msg:    "using user=test-user host=192.0.2.10 password=secret path=/Users/example/.ssh/key",
		Fields: map[string]string{
			"host":     "192.0.2.10",
			"username": "test-user",
			"password": "secret",
			"vm":       "vm-live",
		},
	})

	got := runtime.snap.Logs[0]
	rendered := got.Msg + " " + strings.Join([]string{got.Fields["host"], got.Fields["username"], got.Fields["password"], got.Fields["vm"]}, " ")
	for _, secret := range []string{"192.0.2.10", "test-user", "secret", "/Users/example"} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("log exposed sensitive detail %q: %#v", secret, got)
		}
	}
	if got.Fields["vm"] != "vm-live" {
		t.Fatalf("non-sensitive field changed: %#v", got.Fields)
	}
}
