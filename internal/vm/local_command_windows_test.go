// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestLocalWindowsLongPowerShellCommand(t *testing.T) {
	command := encodedPowerShellCommand("# " + strings.Repeat("padding", 1500) + "\n[Console]::Write('long-command-ok')")
	if len(command) <= 8191 {
		t.Fatal("test must exceed cmd.exe's limit")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := runLocalServiceCommand(ctx, localServiceClient{}, command)
	if err != nil || out != "long-command-ok" {
		t.Fatalf("output=%q error=%v", out, err)
	}
}

func TestLocalWindowsLockRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Give this test its own mutex and events, independent of installed services.
	script := strings.ReplaceAll(windowsServiceLockScript, "NOCAService", "NOCATestService")
	stream, err := openLocalServiceLockStream(encodedPowerShellCommand(script), "windows")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.close()
	if err := stream.awaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	out, err := stream.run(ctx, localServiceClient{}, encodedPowerShellCommand("[Console]::Write('locked-ok')"))
	if err != nil || out != "locked-ok" {
		t.Fatalf("output=%q error=%v", out, err)
	}
	stream.release()
}
