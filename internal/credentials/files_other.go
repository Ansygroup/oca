// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package credentials

import "os"

const noFollow = 0

func ownedByUser(_ string, info os.FileInfo) bool { return false }

func trustedSystemSymlink(string, os.FileInfo) bool { return false }
