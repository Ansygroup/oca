// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/big"
)

var sandboxAdjectives = []string{
	"rapid", "aero", "dawn", "brisk", "astro", "cuda", "bold", "ember",
	"fermi", "flux", "gpu", "gleam", "grace", "jolly", "swift", "lucid",
	"agile", "link", "peppy", "solar",
}

var sandboxNouns = []string{
	"beam", "chip", "hive", "comet", "core", "agent", "mesh", "hawk",
	"forge", "stars", "seed", "dock", "cloud", "light", "pipe", "qubit",
	"raven", "ship", "flow", "grid",
}

const sandboxSuffixAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

type NameGenerator struct {
	pick func(int) int
}

func NewNameGenerator() *NameGenerator {
	return &NameGenerator{
		pick: cryptoIndex,
	}
}

func NewNameGeneratorWithSeed(seed int64) *NameGenerator {
	counter := uint64(0)
	return &NameGenerator{
		pick: func(limit int) int {
			index := seededIndex(seed, counter, limit)
			counter++
			return index
		},
	}
}

func cryptoIndex(limit int) int {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(limit)))
	if err != nil {
		panic(fmt.Sprintf("crypto random index: %v", err))
	}
	return int(n.Int64())
}

func seededIndex(seed int64, counter uint64, limit int) int {
	var input [16]byte
	binary.LittleEndian.PutUint64(input[:8], uint64(seed))
	binary.LittleEndian.PutUint64(input[8:], counter)
	sum := sha256.Sum256(input[:])
	return int(binary.LittleEndian.Uint64(sum[:8]) % uint64(limit))
}

func (g *NameGenerator) SandboxName() string {
	adjective := sandboxAdjectives[g.pick(len(sandboxAdjectives))]
	noun := sandboxNouns[g.pick(len(sandboxNouns))]
	// OpenShell v0.1.4 limits sandbox names to 19 characters. The curated
	// words are at most five characters, so they remain whole and readable.
	// Seven Crockford-base32 characters add 35 independent random bits while
	// avoiding ambiguous letters in names copied from a terminal.
	suffix := make([]byte, 7)
	for i := range suffix {
		suffix[i] = sandboxSuffixAlphabet[g.pick(len(sandboxSuffixAlphabet))]
	}
	return fmt.Sprintf("%s-%s-%s", adjective, noun, suffix)
}
