// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"
)

func TestTypedManifestSignatureSurvivesJSON(t *testing.T) {
	type entry struct {
		Path      string `json:"path"`
		Directory bool   `json:"directory"`
		Size      int64  `json:"size"`
		SHA256    string `json:"sha256"`
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := value{"entries": []entry{{Path: "nested/日本語<&.txt", Size: 24}}, "roots": []string{"/tmp/input<&"}}
	proof, err := Sign(key, body)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	var decoded value
	decoder := json.NewDecoder(bytes.NewReader(wire))
	decoder.UseNumber()
	if err = decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if _, err = Verify(decoded, PublicKey(key)); err != nil {
		t.Fatal(err)
	}
}
