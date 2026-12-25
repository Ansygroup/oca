// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import "os"

// HostEnvironment binds companion agents to this CLI even when it was invoked
// by absolute path instead of installed on PATH. Never pass this to a sandbox.
func HostEnvironment() []string {
	environment := os.Environ()
	if os.Getenv("NOCA_CREDENTIAL_COMMAND") == "" {
		if executable, err := os.Executable(); err == nil {
			environment = append(environment, "NOCA_CREDENTIAL_COMMAND="+executable)
		}
	}
	return append(environment, "NOCA_CREDENTIAL_ROOT="+DefaultRoot())
}
