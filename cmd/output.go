// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"io"
	"strings"
)

// wantJSON reports whether the global --output flag selects JSON.
func wantJSON() bool {
	return strings.EqualFold(strings.TrimSpace(output), "json")
}

// writeJSON pretty-prints v as JSON followed by a newline.
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
