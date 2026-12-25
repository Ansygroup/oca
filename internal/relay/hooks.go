// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"errors"
)

// Hooks binds capabilities to the shared authenticated transport. The relay
// package does not import MCP transports, VM management, or file transfer code.
type Hooks struct {
	Scope    func(string, map[string]any, map[string]any) (map[string]any, error)
	Validate func(string, map[string]any, string) error
	Prepare  func(*LedgerTx, string, string, []any) (map[string]any, error)
	Session  func(context.Context, *Ledger, string, string, map[string]any, *RelaySession)
	Control  func(context.Context, *Ledger, map[string]any, string, map[string]any) (map[string]any, error)
}

func ErrorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return "mcp_relay_unavailable"
}
