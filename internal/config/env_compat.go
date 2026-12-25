// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"strings"
)

// ApplyLegacyEnv copies pre-rename NOCA_* environment variables to their
// OCA_* names when the new name is unset, so existing operator setups
// keep working after the rename. The new name always wins. Child
// processes inherit the copied values. See docs/oca-migration.md.
func ApplyLegacyEnv() {
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, "NOCA_") {
			continue
		}
		newName := "OCA_" + strings.TrimPrefix(name, "NOCA_")
		if _, exists := os.LookupEnv(newName); !exists {
			_ = os.Setenv(newName, value)
		}
	}
}
