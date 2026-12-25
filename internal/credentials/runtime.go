// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func RuntimeDirectory() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	root := filepath.Join(base, "noca-credentials")
	if err := EnsureDirectory(root); err != nil {
		return "", err
	}
	if !memoryFilesystem(root) {
		return "", ErrUnsupported
	}
	return root, nil
}

func RuntimeName(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:])
}

// Materialize writes only into an owned memory-backed directory. Caller owns
// the runtime lifecycle and removes the file after the consumer has stopped.
func Materialize(identity string, value []byte) (string, error) {
	root, err := RuntimeDirectory()
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, RuntimeName(identity))
	if err := WritePrivate(path, value); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Store) Materialize(ctx context.Context, ref string) (string, error) {
	value, err := s.Read(ctx, ref)
	if err != nil {
		return "", err
	}
	return Materialize(ref, value)
}

func ReleaseRuntime(identity string) error {
	root, err := RuntimeDirectory()
	if err != nil {
		return err
	}
	path := filepath.Join(root, RuntimeName(identity))
	if _, err := ReadPrivate(path, false); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return os.Remove(path)
}

func IsRuntimePath(path string) bool {
	root, err := RuntimeDirectory()
	if err != nil {
		return false
	}
	return strings.HasPrefix(filepath.Clean(path), root+string(os.PathSeparator)) && memoryFilesystem(path)
}
