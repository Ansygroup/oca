// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ansy/oca/internal/config"
	"github.com/gofrs/flock"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "noca-sandbox-tests-*")
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "create sandbox test home: %v\n", err)
		os.Exit(1)
	}
	if err := os.Setenv("HOME", home); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "set sandbox test home: %v\n", err)
		_ = os.RemoveAll(home)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func TestWithSandboxPolicyLockSerializesSameSandboxAndAllowsDifferentSandboxes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	holderCtx, cancelHolder := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelHolder()
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstResult := make(chan error, 1)
	go func() {
		firstResult <- withSandboxPolicyLock(holderCtx, "sbx-shared", func() error {
			close(firstEntered)
			select {
			case <-releaseFirst:
				return nil
			case <-holderCtx.Done():
				return holderCtx.Err()
			}
		})
	}()
	select {
	case <-firstEntered:
	case err := <-firstResult:
		t.Fatalf("first withSandboxPolicyLock() returned before callback entry: %v", err)
	case <-holderCtx.Done():
		t.Fatalf("first same-sandbox callback did not start: %v", holderCtx.Err())
	}

	var sameCallbackCalled atomic.Bool
	contenderCtx, cancelContender := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := withSandboxPolicyLock(contenderCtx, "sbx-shared", func() error {
		sameCallbackCalled.Store(true)
		return nil
	})
	cancelContender()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("same-sandbox contender error = %v, want deadline exceeded", err)
	}
	if sameCallbackCalled.Load() {
		t.Fatal("same-sandbox contender callback executed while holder was active")
	}

	var differentCallbackCalled atomic.Bool
	differentCtx, cancelDifferent := context.WithTimeout(context.Background(), time.Second)
	err = withSandboxPolicyLock(differentCtx, "sbx-different", func() error {
		differentCallbackCalled.Store(true)
		return nil
	})
	cancelDifferent()
	if err != nil {
		t.Fatalf("different-sandbox contender error = %v", err)
	}
	if !differentCallbackCalled.Load() {
		t.Fatal("different-sandbox contender callback did not execute")
	}

	close(releaseFirst)
	select {
	case err := <-firstResult:
		if err != nil {
			t.Fatalf("first withSandboxPolicyLock() error = %v", err)
		}
	case <-holderCtx.Done():
		t.Fatalf("first withSandboxPolicyLock() did not finish: %v", holderCtx.Err())
	}
}

func TestWithSandboxPolicyLockCanceledWaitDoesNotExecuteCallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	holderCtx, cancelHolder := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelHolder()
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstResult := make(chan error, 1)
	go func() {
		firstResult <- withSandboxPolicyLock(holderCtx, "sbx-canceled", func() error {
			close(firstEntered)
			select {
			case <-releaseFirst:
				return nil
			case <-holderCtx.Done():
				return holderCtx.Err()
			}
		})
	}()
	select {
	case <-firstEntered:
	case err := <-firstResult:
		t.Fatalf("lock holder returned before callback entry: %v", err)
	case <-holderCtx.Done():
		t.Fatalf("lock holder callback did not start: %v", holderCtx.Err())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var callbackCalled atomic.Bool
	err := withSandboxPolicyLock(ctx, "sbx-canceled", func() error {
		callbackCalled.Store(true)
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("withSandboxPolicyLock() error = %v, want context canceled", err)
	}
	if !strings.Contains(err.Error(), "sbx-canceled") {
		t.Fatalf("withSandboxPolicyLock() error = %v, want sandbox context", err)
	}
	if callbackCalled.Load() {
		t.Fatal("callback executed after canceled lock wait")
	}

	close(releaseFirst)
	select {
	case err := <-firstResult:
		if err != nil {
			t.Fatalf("lock holder error = %v", err)
		}
	case <-holderCtx.Done():
		t.Fatalf("lock holder did not finish: %v", holderCtx.Err())
	}
}

func TestWithSandboxPolicyLockWaitsForExternalFlock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	lockPath := sandboxPolicyLockPath("sbx-external")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	external := flock.New(lockPath, flock.SetPermissions(0o600))
	locked, err := external.TryLock()
	if err != nil {
		t.Fatalf("external TryLock() error = %v", err)
	}
	if !locked {
		t.Fatal("external TryLock() = false")
	}
	defer func() {
		if err := external.Unlock(); err != nil {
			t.Errorf("external Unlock() error = %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var callbackCalled atomic.Bool
	err = withSandboxPolicyLock(ctx, "sbx-external", func() error {
		callbackCalled.Store(true)
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("withSandboxPolicyLock() error = %v, want deadline exceeded", err)
	}
	if !strings.Contains(err.Error(), "sbx-external") {
		t.Fatalf("withSandboxPolicyLock() error = %v, want sandbox context", err)
	}
	if callbackCalled.Load() {
		t.Fatal("callback executed while external flock was held")
	}
}

func TestSandboxPolicyLockUsesPrivateHashedPathAndPermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rawSandboxID := "../../sandbox/with credentials=distinctive-secret"
	lockPath := sandboxPolicyLockPath(rawSandboxID)
	wantDir := filepath.Join(config.Dir(), "policy-locks")
	if filepath.Dir(lockPath) != wantDir {
		t.Fatalf("lock directory = %q, want %q", filepath.Dir(lockPath), wantDir)
	}
	if strings.Contains(lockPath, rawSandboxID) || strings.Contains(lockPath, "distinctive-secret") {
		t.Fatalf("lock path exposes raw sandbox ID: %q", lockPath)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}\.lock$`).MatchString(filepath.Base(lockPath)) {
		t.Fatalf("lock filename = %q, want SHA-256 hex", filepath.Base(lockPath))
	}

	err := withSandboxPolicyLock(context.Background(), rawSandboxID, func() error {
		lockInfo, err := os.Stat(lockPath)
		if err != nil {
			return err
		}
		if got := lockInfo.Mode().Perm(); got != 0o600 {
			t.Fatalf("lock file mode = %#o, want 0600", got)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withSandboxPolicyLock() error = %v", err)
	}
	dirInfo, err := os.Stat(wantDir)
	if err != nil {
		t.Fatalf("Stat(lock directory) error = %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("lock directory mode = %#o, want 0700", got)
	}
}
