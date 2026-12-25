// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

type GridPreset string

const (
	Grid1x1 GridPreset = "1x1"
	Grid2x2 GridPreset = "2x2"
	Grid3x3 GridPreset = "3x3"
)

func PageSizeForGrid(grid GridPreset) int {
	switch grid {
	case Grid2x2:
		return 4
	case Grid3x3:
		return 9
	default:
		return 1
	}
}

type VMView struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Status      string `json:"status"`
	DesktopType string `json:"desktopType"`
	DesktopHost string `json:"desktopHost"`
	DesktopPort int    `json:"desktopPort"`
	// HasDesktopPassword tells the page a password can be fetched,
	// without carrying the password itself in the inventory payload.
	// The page checks it before requesting, so an unavailable password
	// is a stated state, not a failed request in the console.
	HasDesktopPassword bool `json:"hasDesktopPassword"`
}

type DesktopCredentials struct {
	DesktopPassword string `json:"desktopPassword"`
}
