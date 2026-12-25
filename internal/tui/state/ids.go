// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

func hex4() string {
	out := make([]byte, 2)
	if _, err := rand.Read(out); err != nil {
		panic(fmt.Sprintf("crypto random id: %v", err))
	}
	return hex.EncodeToString(out)
}
