// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLocalCommandKeepsDiagnosticsOutOfStdout(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			command := localDiagnosticTestCommand(fail)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			out, err := runLocalServiceCommand(ctx, localServiceClient{}, command)
			if out != `{"state":"running"}` {
				t.Errorf("stdout contaminated: %q", out)
			}
			checkLocalDiagnosticError(t, fail, err)
		})
	}
}

func localDiagnosticTestCommand(fail bool) string {
	command := `printf '{"state":"running"}'; printf 'diagnostic only\n' >&2`
	if fail {
		command += "; exit 7"
	}
	if runtime.GOOS == "windows" {
		script := `Write-Progress -Activity 'Preparing test module' -Status 'Loading' -PercentComplete 50
[Console]::Error.WriteLine('diagnostic only')
[Console]::Out.Write('{"state":"running"}')`
		if fail {
			script += "\nexit 7"
		}
		command = encodedPowerShellCommand(script)
	}
	return command
}

func checkLocalDiagnosticError(t *testing.T, fail bool, err error) {
	t.Helper()
	if !fail {
		if err != nil {
			t.Fatalf("successful command returned an error: %v", err)
		}
		return
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("exit status not preserved: %v", err)
	}
	if !strings.Contains(err.Error(), "diagnostic only") {
		t.Fatalf("stderr lost from error: %v", err)
	}
}
