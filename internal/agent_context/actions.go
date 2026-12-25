// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent_context

import (
	_ "embed" // Enables the go:embed directive for actions.md.
	"strings"
)

//go:embed actions.md
var actionsDoc string

func ActionsDoc() string {
	return strings.TrimSpace(actionsDoc)
}
