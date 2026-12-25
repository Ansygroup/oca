// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"encoding/hex"
)

func HexID(s string, length int) bool {
	b, err := hex.DecodeString(s)
	return len(s) == length && err == nil && hex.EncodeToString(b) == s
}

func (s *Ledger) Authenticate(ctx context.Context, proof, peer value) (value, value, error) {
	body := Object(proof["body"])
	if err := ValidateProof(body); err != nil {
		return nil, nil, err
	}
	var scope value
	_, err := s.Transaction(ctx, func(tx *LedgerTx) (value, error) {
		var err error
		scope, err = ActiveScope(tx, Text(body["scope"]), true)
		if err != nil {
			return nil, err
		}
		identity := Object(scope["identity"])
		if _, err = Verify(proof, Text(identity["public_key"])); err != nil {
			return nil, err
		}
		if body["generation"] != identity["generation"] {
			return nil, Failure("relay_access_denied")
		}
		if peer != nil && !SamePeer(peer, identity) {
			return nil, Failure("relay_access_denied")
		}
		return nil, RememberNonce(ctx, tx, body)
	})
	return body, scope, err
}

func SamePeer(peer, identity value) bool {
	return Integer(peer["pid"]) && Integer(peer["uid"]) &&
		Number(peer["pid"]) == Number(identity["pid"]) && Number(peer["uid"]) == Number(identity["uid"])
}

func RememberNonce(ctx context.Context, tx *LedgerTx, body value) error {
	if _, err := tx.Conn.ExecContext(ctx, "DELETE FROM nonces WHERE issued<?", Now()-600); err != nil {
		return err
	}
	result, err := tx.Conn.ExecContext(ctx, "INSERT OR IGNORE INTO nonces VALUES(?,?,?,?)", body["scope"], body["generation"], body["nonce"], Number(body["issued"]))
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err == nil && changed != 1 {
		return Failure("relay_replayed")
	}
	return err
}

func ValidateProof(body value) error {
	if len(body) != 7 || Number(body["version"]) != Version || Object(body["payload"]) == nil {
		return Failure("relay_access_denied")
	}
	for k, length := range map[string]int{"scope": 64, "generation": 32, "channel": 32, "nonce": 32} {
		if !HexID(Text(body[k]), length) {
			return Failure("relay_access_denied")
		}
	}
	if n := Number(body["issued"]); n < Now()-300 || n > Now()+30 {
		return Failure("relay_proof_expired")
	}
	return nil
}
