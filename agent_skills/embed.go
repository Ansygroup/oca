// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent_skills

import "embed"

const SkillName = "oca-cli"

// FS contains the editable skill source packaged into released binaries.
//
//go:embed oca-cli/**
var FS embed.FS
