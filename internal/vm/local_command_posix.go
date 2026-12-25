// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package vm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func localServiceCommand(ctx context.Context, command string) *exec.Cmd {
	process := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	process.Cancel = func() error { return terminateLocalServiceCommand(process) }
	process.WaitDelay = 2 * time.Second
	return process
}

// Signal the whole operation, including nested shells. TERM gives the lock
// interpreter a chance to run its cleanup trap; KILL bounds stubborn children.
func terminateLocalServiceCommand(process *exec.Cmd) error {
	// Freeze the group before signalling: otherwise a shell can advance after
	// its foreground child receives TERM but before the shell receives it.
	group := -process.Process.Pid
	err := syscall.Kill(group, syscall.SIGSTOP)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	if err != nil {
		return err
	}
	err = syscall.Kill(group, syscall.SIGTERM)
	// Resume even if TERM failed so no process is left suspended.
	resumeErr := syscall.Kill(group, syscall.SIGCONT)
	if err != nil {
		return err
	}
	if resumeErr != nil && !errors.Is(resumeErr, syscall.ESRCH) {
		return resumeErr
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(-process.Process.Pid, 0), syscall.ESRCH) {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	err = syscall.Kill(-process.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
