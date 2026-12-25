// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package managedgateway

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func terminateProcess(pid int) error           { return syscall.Kill(pid, syscall.SIGTERM) }
func configureStandaloneProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
func processFileUID(info os.FileInfo) (int, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("inspect process UID: unsupported stat metadata")
	}
	return int(stat.Uid), nil
}
