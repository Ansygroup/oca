// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"
	"time"
)

type Toast struct {
	Message string
	At      time.Time
	TTL     time.Duration
}

func NewToast(message string) Toast {
	return Toast{Message: message, At: time.Now(), TTL: 4 * time.Second}
}

func (t Toast) View() string {
	if !t.Active() {
		return ""
	}
	return styles.Accent.Render("» " + t.Message)
}

func (t Toast) Active() bool {
	if strings.TrimSpace(t.Message) == "" {
		return false
	}
	ttl := t.TTL
	if ttl <= 0 {
		ttl = 4 * time.Second
	}
	return time.Since(t.At) < ttl
}
