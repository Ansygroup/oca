// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"time"
)

func (s *Runtime) advance(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.snap.Now = now

	active, queued := 0, 0
	for _, t := range s.snap.Tasks {
		switch t.Status {
		case TaskRunning, TaskPlanning, TaskExecuting:
			active++
		case TaskQueued:
			queued++
		}
	}
	s.snap.ActiveTasks = active
	s.snap.Queued = queued
}
