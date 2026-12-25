// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func localServiceCommand(ctx context.Context, command string) *exec.Cmd {
	process := exec.CommandContext(ctx, "cmd.exe")
	// cmd.exe uses its own quoting rules, not CommandLineToArgvW.
	process.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
	// These generated commands can exceed cmd.exe's 8191-character limit.
	// Keep PowerShell's original argument quoting when bypassing cmd.exe.
	if name, args, ok := strings.Cut(command, " "); ok && (strings.EqualFold(name, "powershell") || strings.EqualFold(name, "powershell.exe")) {
		process = exec.CommandContext(ctx, "powershell.exe")
		process.SysProcAttr = &syscall.SysProcAttr{CmdLine: "powershell.exe " + args}
	}
	// Let the CLI handle Ctrl+C and terminate the tree; otherwise the console
	// can kill the parent before taskkill has a chance to find its children.
	process.SysProcAttr.CreationFlags = windows.CREATE_NEW_PROCESS_GROUP
	process.Cancel = func() error { return terminateLocalServiceCommand(process) }
	process.WaitDelay = 2 * time.Second
	return process
}

func terminateLocalServiceCommand(process *exec.Cmd) error {
	// Killing only cmd.exe/PowerShell leaves its active installer children alive.
	return exec.Command("taskkill.exe", "/PID", strconv.Itoa(process.Process.Pid), "/T", "/F").Run()
}
