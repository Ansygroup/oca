// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Owners checks local application files only. Journals are recovery records,
// not active consumers. External files and remote clients require explicit
// retirement by their owner; no automatic garbage collection guesses this.
func Owners(root, ref string) ([]string, error) {
	if !ValidReference(ref) {
		return nil, ErrCorrupt
	}
	owners := []string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return ErrDenied
		}
		raw, err := readOwnershipCandidate(path, entry)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte(ref)) {
			owners = append(owners, path)
		}
		return nil
	})
	return owners, err
}

func readOwnershipCandidate(path string, entry fs.DirEntry) ([]byte, error) {
	name := entry.Name()
	if entry.IsDir() {
		if name == "credential-generations" || name == "credential-migrations" || name == "encrypted-credentials" {
			return nil, filepath.SkipDir
		}
		return nil, nil
	}
	if entry.Type()&os.ModeSymlink != 0 || name == "vm-credential-cleanup.json" || strings.Contains(name, "credential-migration") {
		return nil, nil
	}
	if !ownershipCandidateName(name) {
		return nil, nil
	}

	info, err := entry.Info()
	if err != nil {
		return nil, ErrDenied
	}
	if !info.Mode().IsRegular() || info.Size() > MaxBytes {
		return nil, nil
	}
	raw, err := readOwnedFile(path, false, name == "key", MaxBytes)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func ownershipCandidateName(name string) bool {
	ext := filepath.Ext(name)
	return ext == ".yaml" || ext == ".toml" || ext == ".json" || name == "key" || strings.HasSuffix(name, ".credential-ref") || name == "api-key-ref"
}
