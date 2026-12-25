// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

// Serialize start/stop across CLI processes. The child does not take this lock:
// its parent holds it until the child has bound and published its own identity.
func (s *Supervisor) withLifecycleLock(fn func() error) (result error) {
	if err := os.MkdirAll(filepath.Dir(s.PIDPath), 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lock := flock.New(s.PIDPath+".lock", flock.SetPermissions(0o600))
	locked, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return fmt.Errorf("acquire router lifecycle lock: %w", err)
	}
	if !locked {
		return errors.New("timed out acquiring router lifecycle lock")
	}
	defer func() { result = errors.Join(result, lock.Unlock()) }()
	return fn()
}
