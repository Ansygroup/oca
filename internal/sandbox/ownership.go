// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ansy/oca/internal/config"
	"github.com/gofrs/flock"
)

const (
	ManagedByLabel    = "oca.nvidia.com/managed-by"
	ManagedByValue    = "oca-cli"
	InstallationLabel = "oca.nvidia.com/installation-id"

	// Legacy label keys/value from before the OCA rename. Existing sandboxes
	// carry these; recovery matching accepts them so they stay visible.
	LegacyManagedByLabel    = "noca.nvidia.com/managed-by"
	LegacyManagedByValue    = "noca-cli"
	LegacyInstallationLabel = "noca.nvidia.com/installation-id"
)

// ManagedByMatches reports whether live labels identify a sandbox managed by
// this CLI, accepting both current and pre-rename ownership labels.
func ManagedByMatches(labels map[string]string, installationID string) bool {
	if labels[ManagedByLabel] == ManagedByValue && labels[InstallationLabel] == installationID {
		return true
	}
	return labels[LegacyManagedByLabel] == LegacyManagedByValue &&
		labels[LegacyInstallationLabel] == installationID
}

func InstallationID() (value string, returnErr error) {
	path := config.InstallationIDPath()
	if existing, err := ReadInstallationID(); err == nil {
		return existing, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	lock := flock.New(config.InstallationIDLockPath(), flock.SetPermissions(0o600))
	if err := lock.Lock(); err != nil {
		return "", fmt.Errorf("lock OCA installation ID: %w", err)
	}
	defer func() {
		if err := lock.Unlock(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("unlock OCA installation ID: %w", err))
		}
	}()

	// Another process may have created the ID while this caller waited.
	if existing, err := ReadInstallationID(); err == nil {
		return existing, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	value = hex.EncodeToString(b)
	if err := atomicOwnerWrite(path, []byte(value+"\n")); err != nil {
		return "", err
	}
	return value, nil
}

// ReadInstallationID returns the existing installation identity without
// creating one. Read-only inventory commands use this to avoid mutating local
// ownership state merely because a gateway contains live sandboxes.
func ReadInstallationID() (string, error) {
	path := config.InstallationIDPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(data))
	if len(value) == 32 {
		if _, err := hex.DecodeString(value); err == nil {
			return value, nil
		}
	}
	return "", fmt.Errorf("invalid OCA installation ID in %s", path)
}

func atomicOwnerWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".installation-id-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
