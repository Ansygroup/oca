// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package credentials

import "syscall"

func memoryFilesystem(path string) bool {
	var info syscall.Statfs_t
	if syscall.Statfs(path, &info) != nil {
		return false
	}
	kind := uint32(info.Type)
	return kind == 0x01021994 || kind == 0x858458f6 // tmpfs or ramfs
}
