// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/gofrs/flock"
)

func NewLock(path string) (*flock.Flock, error) {
	if err := EnsureDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		return nil, ErrDenied
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedByUser(path, info) {
		return nil, ErrDenied
	}
	if err := file.Chmod(0o600); err != nil {
		return nil, ErrDenied
	}
	return flock.New(path, flock.SetPermissions(0o600), flock.SetFlag(os.O_RDWR|os.O_CREATE|noFollow)), nil
}

func validateParents(path string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return ErrDenied
	}
	for parent := filepath.Dir(path); parent != "/"; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return ErrDenied
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if !trustedSystemSymlink(parent, info) {
				return ErrDenied
			}
		} else if !info.IsDir() {
			return ErrDenied
		}
	}
	return nil
}

func EnsureDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return ErrDenied
	}
	if err := validateParents(path); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return ErrDenied
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownedByUser(path, info) {
		return ErrDenied
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return ErrDenied
	}
	return nil
}

// ReadPrivate validates the descriptor before tightening legacy permissions.
func ReadPrivate(path string, tighten bool) ([]byte, error) {
	return readPrivateLimit(path, tighten, MaxBytes)
}

func readPrivateLimit(path string, tighten bool, limit int64) ([]byte, error) {
	return readOwnedFile(path, tighten, true, limit)
}

// Metadata can be world-readable; descriptor ownership, type and size still
// matter. Secret material must use ReadPrivate instead.
func readOwnedFile(path string, tighten, private bool, limit int64) ([]byte, error) {
	if err := validateParents(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedByUser(path, info) {
		return nil, ErrDenied
	}
	if tighten {
		if err := f.Chmod(0o600); err != nil {
			return nil, ErrDenied
		}
	} else if private && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, ErrDenied
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, ErrCorrupt
	}
	return data, nil
}

func WritePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := EnsureDirectory(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || !ownedByUser(path, info) {
			return ErrDenied
		}
	} else if !os.IsNotExist(err) {
		return ErrDenied
	}
	f, err := os.CreateTemp(dir, ".credential-*.tmp")
	if err != nil {
		return ErrDenied
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	if err := f.Chmod(0o600); err != nil {
		return ErrDenied
	}
	if _, err := f.Write(data); err != nil {
		return ErrUnavailable
	}
	if err := f.Sync(); err != nil {
		return ErrUnavailable
	}
	if err := f.Close(); err != nil {
		return ErrUnavailable
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return ErrUnavailable
	}
	parent, err := os.Open(dir)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = parent.Close() }()
	if err := parent.Sync(); err != nil {
		return ErrUnavailable
	}
	return nil
}
