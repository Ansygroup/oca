// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ansy/oca/internal/config"
	"github.com/gofrs/flock"
)

const (
	acquirePolicyLockError = "acquire policy lock for sandbox %q: %w"
	policyLockPollInterval = 10 * time.Millisecond
)

var sandboxPolicyGates sync.Map

type policyGate struct {
	ch chan struct{}
}

func newPolicyGate() *policyGate {
	gate := &policyGate{ch: make(chan struct{}, 1)}
	gate.ch <- struct{}{}
	return gate
}

func (g *policyGate) acquire(ctx context.Context) error {
	select {
	case <-g.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *policyGate) release() {
	g.ch <- struct{}{}
}

func withSandboxPolicyLock(ctx context.Context, sandboxID string, fn func() error) (returnErr error) {
	lockPath, err := prepareSandboxPolicyLock(sandboxID)
	if err != nil {
		return fmt.Errorf("prepare policy lock for sandbox %q: %w", sandboxID, err)
	}

	gate := sandboxPolicyGateForPath(lockPath)
	if err := gate.acquire(ctx); err != nil {
		return fmt.Errorf(acquirePolicyLockError, sandboxID, err)
	}
	defer gate.release()

	fileLock := flock.New(lockPath, flock.SetPermissions(0o600))
	locked, err := fileLock.TryLockContext(ctx, policyLockPollInterval)
	if err != nil {
		return fmt.Errorf(acquirePolicyLockError, sandboxID, err)
	}
	if !locked {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf(acquirePolicyLockError, sandboxID, err)
		}
		return fmt.Errorf("acquire policy lock for sandbox %q: lock unavailable", sandboxID)
	}
	defer func() {
		if err := fileLock.Unlock(); err != nil {
			unlockErr := fmt.Errorf("release policy lock for sandbox %q: %w", sandboxID, err)
			if returnErr == nil {
				returnErr = unlockErr
			} else {
				returnErr = errors.Join(returnErr, unlockErr)
			}
		}
	}()

	return fn()
}

func sandboxPolicyLockPath(sandboxID string) string {
	digest := sha256.Sum256([]byte(sandboxID))
	filename := hex.EncodeToString(digest[:]) + ".lock"
	return filepath.Join(config.Dir(), "policy-locks", filename)
}

func prepareSandboxPolicyLock(sandboxID string) (string, error) {
	lockPath, err := filepath.Abs(sandboxPolicyLockPath(sandboxID))
	if err != nil {
		return "", err
	}
	lockPath = filepath.Clean(lockPath)
	lockDir := filepath.Dir(lockPath)
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return "", fmt.Errorf("create lock directory: %w", err)
	}
	if err := os.Chmod(lockDir, 0o700); err != nil {
		return "", fmt.Errorf("restrict lock directory permissions: %w", err)
	}

	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", fmt.Errorf("create lock file: %w", err)
	}
	if err := lockFile.Chmod(0o600); err != nil {
		_ = lockFile.Close()
		return "", fmt.Errorf("restrict lock file permissions: %w", err)
	}
	if err := lockFile.Close(); err != nil {
		return "", fmt.Errorf("close lock file: %w", err)
	}
	return lockPath, nil
}

func sandboxPolicyGateForPath(path string) *policyGate {
	canonicalPath := filepath.Clean(path)
	if existing, ok := sandboxPolicyGates.Load(canonicalPath); ok {
		return existing.(*policyGate)
	}
	gate := newPolicyGate()
	actual, _ := sandboxPolicyGates.LoadOrStore(canonicalPath, gate)
	return actual.(*policyGate)
}
