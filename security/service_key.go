// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package security

import _ "embed" // Embed the pinned service-package verification key in the CLI.

// ServicePackagePublicKey is distributed independently of service archives.
//
//go:embed service-package-signing-public.pub
var ServicePackagePublicKey string
