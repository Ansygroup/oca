// SPDX-License-Identifier: Apache-2.0

// Package vmtransfer implements bounded, staged transfers without sandbox credentials.
package vmtransfer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path"
	"strings"
)

const ChunkSize = 256 * 1024
const MaxBytes int64 = 1024 * 1024 * 1024
const MaxEntries = 10000

type Entry struct {
	Path      string `json:"path"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

func SafePath(s string) bool {
	if s == "" || len(s) > 1024 || strings.HasPrefix(s, "/") || path.Clean(s) != s {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if !safePart(part) {
			return false
		}
	}
	return true
}

func Validate(entries []Entry) error {
	if len(entries) == 0 || len(entries) > MaxEntries {
		return errors.New("transfer_manifest_invalid")
	}
	seen := map[string]Entry{}
	var total int64
	for i, e := range entries {
		if (e.Path != "." && !SafePath(e.Path)) || (i == 0 && e.Path != ".") {
			return errors.New("transfer_manifest_invalid")
		}
		key := strings.ToLower(e.Path)
		if _, ok := seen[key]; ok {
			return errors.New("transfer_path_collision")
		}
		if err := validateParent(i, e, seen); err != nil {
			return err
		}

		if err := validateSize(e, total); err != nil {
			return err
		}
		total += e.Size

		seen[key] = e
	}
	return nil
}

func Hash(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, MaxBytes+1))
	if n > MaxBytes {
		return "", n, errors.New("transfer_size_limit")
	}
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func safePart(part string) bool {
	if strings.HasPrefix(part, ".stage-") || strings.HasPrefix(part, ".backup-") {
		return false
	}
	if part == "." || part == ".." || strings.TrimRight(part, " .") != part || len(part) > 200 {
		return false
	}
	for _, c := range part {
		if c < 32 || strings.ContainsRune(`\:*?"<>|`, c) {
			return false
		}
	}
	base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" {
		return false
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
		return false
	}
	return true
}

func validateSize(e Entry, total int64) error {
	if e.Directory {
		if e.Size != 0 || e.SHA256 != "" {
			return errors.New("transfer_manifest_invalid")
		}
	} else {
		b, err := hex.DecodeString(e.SHA256)
		if err != nil || len(b) != 32 || hex.EncodeToString(b) != e.SHA256 || e.Size < 0 || e.Size > MaxBytes-total {
			return errors.New("transfer_manifest_invalid")
		}
	}
	return nil
}

func validateParent(i int, e Entry, seen map[string]Entry) error {
	if i > 0 {
		parent, ok := seen[strings.ToLower(path.Dir(e.Path))]
		if !ok || !parent.Directory {
			return errors.New("transfer_manifest_invalid")
		}
	}
	return nil
}
