// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

func ExactKeys(v value, keys ...string) bool {
	if len(v) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := v[k]; !ok {
			return false
		}
	}
	return true
}

func PrepareBatch(tx *LedgerTx, scope value, request string, calls []any) (value, error) {
	id := Digest([]any{scope["target"], scope["task"], request})
	batch := value{"target": scope["target"], "task": scope["task"], "request": request, "calls": calls}
	old, err := tx.Get("batch", id)
	if err != nil {
		return nil, err
	}
	if old != nil && !Equal(old, batch) {
		return nil, Failure("relay_approval_changed")
	}
	if err = tx.Put("batch", id, batch); err != nil {
		return nil, err
	}
	for _, v := range calls {
		if err = PrepareCall(tx, scope, request, Object(v)); err != nil {
			return nil, err
		}
	}
	return value{"request_id": request, "call_count": len(calls)}, nil
}
func PrepareCall(tx *LedgerTx, scope value, request string, call value) error {
	id := Digest([]any{scope["target"], scope["task"], call["call_id"]})
	old, err := tx.Get("call", id)
	if err != nil {
		return err
	}
	if old != nil {
		for k, v := range call {
			if !Equal(old[k], v) {
				return Failure("relay_approval_changed")
			}
		}
		return nil
	}
	record := CopyValue(call)
	record["target"], record["task"], record["request"], record["state"], record["expires"] = scope["target"], scope["task"], request, "pending", Now()+4*3600
	return tx.Put("call", id, record)
}
