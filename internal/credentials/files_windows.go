// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"unsafe"
)

const noFollow = 0

func ownedByUser(path string, _ os.FileInfo) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	security, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := security.Owner()
	if err != nil {
		return false
	}
	token := windows.GetCurrentProcessToken()
	identity, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	if owner.Equals(identity.User.Sid) {
		return true
	}
	return matchesDefaultOwner(token, owner)
}

func trustedSystemSymlink(string, os.FileInfo) bool { return false }

// TOKEN_OWNER is the default owner for newly created objects. It is distinct
// from TokenPrimaryGroup and may be the Administrators SID when elevated.
func matchesDefaultOwner(token windows.Token, owner *windows.SID) bool {
	var size uint32
	if err := windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &size); err != windows.ERROR_INSUFFICIENT_BUFFER {
		return false
	}
	if size < uint32(unsafe.Sizeof(uintptr(0))) {
		return false
	}
	buffer := make([]byte, size)
	if windows.GetTokenInformation(token, windows.TokenOwner, &buffer[0], size, &size) != nil {
		return false
	}
	defaultOwner := *(**windows.SID)(unsafe.Pointer(&buffer[0]))
	matches := defaultOwner != nil && owner.Equals(defaultOwner)
	runtime.KeepAlive(buffer)
	return matches
}
