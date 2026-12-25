// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"os"
	"strings"
	"unicode"
)

type desktopProvisionError struct {
	message string
	cause   error
}

func (e *desktopProvisionError) Error() string { return e.message }
func (e *desktopProvisionError) Unwrap() error { return e.cause }

// reportDesktopProvision accepts output ONLY from credential-free commands.
// Save failure evidence on the host before the caller can delete the failed VM.
// The callback receives full diagnostics; the CLI gates these on --verbose.
func reportDesktopProvision(ctx context.Context, output string, err error, report func(string)) error {
	if err != nil {
		output += "\n" + err.Error()
	}
	output = strings.ReplaceAll(output, "\r\n", "\n")
	output = strings.ReplaceAll(output, "\r", "\n")
	output = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, output)
	output = strings.TrimSpace(output)
	if report != nil && output != "" {
		for _, line := range strings.Split(output, "\n") {
			report(line)
		}
	}
	if err == nil {
		return nil
	}
	stage := desktopProvisionFailureStage(output)
	if stage == "" {
		stage = "desktop provisioning"
	}
	logPath, logErr := saveDesktopProvisionLog(output)
	message := fmt.Sprintf("%s failed:\n%s", stage, desktopDiagnosticTail(output))
	if logErr != nil {
		message += fmt.Sprintf("\nCould not save provisioning log: %v", logErr)
	} else {
		message += "\nFull provisioning log: " + logPath
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return &desktopProvisionError{message: message, cause: err}
}

func desktopDiagnosticTail(output string) string {
	lines := strings.Split(output, "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	tail := strings.Join(lines, "\n")
	const maxBytes = 4096
	if len(tail) > maxBytes {
		tail = "…" + tail[len(tail)-maxBytes:]
	}
	return tail
}

func saveDesktopProvisionLog(output string) (string, error) {
	file, err := os.CreateTemp("", "noca-desktop-*.log")
	if err != nil {
		return "", err
	}
	_, writeErr := file.WriteString(output + "\n")
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(file.Name())
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	return file.Name(), nil
}
