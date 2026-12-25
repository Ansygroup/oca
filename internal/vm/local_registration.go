// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/gofrs/flock"
)

// Use a separate OS lock so the reservation spans provisioning and registration
// without blocking the short registry transactions used by the workflow. Never
// unlink this file: waiters must all lock the same inode. The OS releases the
// reservation even if the CLI crashes.
func (s *Store) reserveLocalAdd(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ensurePrivateDirectory(filepath.Dir(s.path)); err != nil {
		return nil, fmt.Errorf("create vm registry directory: %w", err)
	}
	lock := flock.New(s.path+".local-add.lock", flock.SetPermissions(0o600))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		_ = lock.Close()
		if err != nil {
			return nil, fmt.Errorf("reserve local registration: %w", err)
		}
		return nil, fmt.Errorf("another local VM registration is in progress; retry after it finishes")
	}
	return func() { _ = lock.Close() }, nil
}
