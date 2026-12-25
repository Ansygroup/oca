// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"errors"
	"strings"
)

// Keep a bounded startup diagnostic, but never expose SSH or remote stderr.
// Only exact listener error codes can select a fixed operator-facing message.
type RelayDiagnostic struct {
	Buffer []byte
}

func (d *RelayDiagnostic) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 8192 - len(d.Buffer); remaining > 0 {
		d.Buffer = append(d.Buffer, p[:min(remaining, len(p))]...)
	}
	return n, nil
}

func (d *RelayDiagnostic) Failure(err error) error {
	var failureCode *Error
	if !errors.As(err, &failureCode) || failureCode.Code != "mcp_relay_unavailable" {
		return err
	}
	for _, line := range strings.Split(string(d.Buffer), "\n") {
		if line == "mcp_relay_unavailable: PermissionError" {
			return Failure("relay_listener_permission_denied")
		}
	}
	return err
}
