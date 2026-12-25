// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type Generation struct {
	Reference string    `json:"reference"`
	State     string    `json:"state"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Store) recordGeneration(ref, state string) error {
	id := sha256.Sum256([]byte(ref))
	raw, _ := json.Marshal(Generation{ref, state, time.Now().UTC()})
	return WritePrivate(filepath.Join(s.Root, "credential-generations", hex.EncodeToString(id[:])+".json"), raw)
}

// Generations includes uncertain writes so operators can recover or explicitly
// retire them. A verified generation is not automatically safe to collect: an
// external configuration may still refer to it.
func (s *Store) Generations() ([]Generation, error) {
	paths, err := filepath.Glob(filepath.Join(s.Root, "credential-generations", "*.json"))
	if err != nil {
		return nil, ErrCorrupt
	}
	entries := []Generation{}
	for _, path := range paths {
		raw, err := ReadPrivate(path, false)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var entry Generation
		if json.Unmarshal(raw, &entry) != nil || !ValidReference(entry.Reference) {
			return nil, ErrCorrupt
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
