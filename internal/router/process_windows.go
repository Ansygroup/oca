// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package router

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// Keep the daemon alive when the launching terminal or CLI session exits:
// a detached process in its own process group, mirroring Setsid on Unix.
func routerProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}
