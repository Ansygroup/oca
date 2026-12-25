// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package harnesscli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"ansy/oca/internal/sandboxpkg"
)

const (
	// liteDefaultTimeout matches the agent's default service request timeout.
	liteDefaultTimeout = 60
	// liteExecMargin covers agent start-up around the service request.
	liteExecMargin = 30
)

// nativeLite runs one of the native agent's lite-* commands.
func (c *Client) nativeLite(ctx context.Context, target string, timeout int, args ...string) (json.RawMessage, error) {
	if c.AgentRuntime != sandboxpkg.RuntimeNative {
		return nil, errors.New("lite commands require a current native-agent Lite sandbox; recreate with noca sandbox create --lite")
	}
	result, err := c.nativeExec(ctx, target, timeout, "", args...)
	var native *nativeError
	// Only an unknown lite-* command means the image predates Lite; other argument
	// errors are the caller's.
	if errors.As(err, &native) && native.Code == "invalid_arguments" && strings.Contains(native.Message, "invalid choice: 'lite-") {
		return nil, errors.New("the sandbox's noca-agent image does not support Lite mode; recreate the sandbox with a newer agent image")
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(result.Stdout), nil
}
