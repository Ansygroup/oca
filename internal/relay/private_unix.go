// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package relay

import (
	"os"
	"syscall"
)

func linkedFile(i os.FileInfo) bool { return i.Mode()&os.ModeSymlink != 0 }
func ownedPrivate(i os.FileInfo) bool {
	s, ok := i.Sys().(*syscall.Stat_t)
	return ok && int(s.Uid) == os.Getuid() && i.Mode().Perm()&0o077 == 0
}
func protectKey(b []byte) ([]byte, error)   { return b, nil }
func unprotectKey(b []byte) ([]byte, error) { return b, nil }
func restrictDirectory(string) error        { return nil }
func privatePathOwner(string) error         { return nil }
