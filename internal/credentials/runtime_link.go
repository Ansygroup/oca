// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
)

// ProtectFile preserves an application's required key pathname as a symlink to
// an owned memory-backed runtime file. Only the adjacent reference is durable.
// Repeated calls restore runtime material after a reboot without changing keys.
func (s *Store) ProtectFile(ctx context.Context, path, family, resource string) error {
	ref, err := s.protectedReference(ctx, path, family, resource)
	if err != nil {
		return err
	}

	target, err := s.Materialize(ctx, ref)
	if err != nil {
		return err
	}
	linked, err := s.validateProtectedDestination(ctx, path, target, ref)
	if err != nil || linked {
		return err
	}

	dir := filepath.Dir(path)
	if err := EnsureDirectory(dir); err != nil {
		return err
	}
	id, err := randomID()
	if err != nil {
		return ErrUnavailable
	}
	temporary := filepath.Join(dir, ".credential-link-"+id)
	if err := os.Symlink(target, temporary); err != nil {
		return ErrDenied
	}
	defer func() { _ = os.Remove(temporary) }()
	if err := os.Rename(temporary, path); err != nil {
		return ErrDenied
	}
	parent, err := os.Open(dir)
	if err != nil {
		return ErrDenied
	}
	defer func() { _ = parent.Close() }()
	return parent.Sync()
}

func (s *Store) ReleaseProtectedFile(path string) error {
	raw, err := ReadPrivate(path+".credential-ref", false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return ReleaseRuntime(strings.TrimSpace(string(raw)))
}

func (s *Store) protectedReference(ctx context.Context, path, family, resource string) (string, error) {
	referencePath := path + ".credential-ref"
	refData, err := ReadPrivate(referencePath, false)
	var ref string
	if os.IsNotExist(err) {
		raw, err := ReadPrivate(path, true)
		if err != nil {
			return "", err
		}
		ref, err = s.Create(ctx, family, resource, raw)
		if err != nil {
			return "", err
		}
		if err := WritePrivate(referencePath, []byte(ref+"\n")); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	} else {
		ref = strings.TrimSpace(string(refData))
	}
	return ref, nil
}

func (s *Store) validateProtectedDestination(ctx context.Context, path, target, ref string) (bool, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		previous, err := os.Readlink(path)
		if err != nil || previous != target {
			return false, ErrDenied
		}
		return true, nil
	} else if err != nil && !os.IsNotExist(err) {
		return false, ErrDenied
	} else if err == nil {
		previous, err := ReadPrivate(path, true)
		if err != nil {
			return false, err
		}
		actual, err := s.Read(ctx, ref)
		if err != nil {
			return false, err
		}
		if !bytes.Equal(previous, actual) {
			return false, ErrConflict
		}
	}
	return false, nil
}
