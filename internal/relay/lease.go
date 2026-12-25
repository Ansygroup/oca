// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"sort"
)

func (s *Ledger) RelayStart(ctx context.Context, target, instance string, names []string, binding ...string) (string, error) {
	epoch := Identifier()
	sort.Strings(names)
	servers := []any{}
	for _, n := range names {
		servers = append(servers, n)
	}
	_, err := s.Transaction(ctx, func(tx *LedgerTx) (value, error) {
		old, err := tx.Get("relay", target)
		if err != nil {
			return nil, err
		}
		if old != nil && Number(old["expires"]) > Now() {
			return nil, Failure("relay_busy")
		}
		vm := ""
		if len(binding) > 0 {
			vm = binding[0]
		}
		if err = tx.Put("relay", target, value{"instance": instance, "epoch": epoch, "servers": servers, "expires": Now() + 30, "vm": vm}); err != nil {
			return nil, err
		}
		return nil, RecoverDispatches(tx, target)
	})
	return epoch, err
}

func RecoverDispatches(tx *LedgerTx, target string) error {
	calls, err := tx.Rows("call")
	if err != nil {
		return err
	}
	for key, call := range calls {
		if call["target"] == target && call["state"] == "dispatching" {
			call["state"] = "unknown"
			if err := tx.Put("call", key, call); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Ledger) RelayTouch(ctx context.Context, target, epoch string, stop bool) error {
	_, err := s.Transaction(ctx, func(tx *LedgerTx) (value, error) {
		relay, err := tx.Get("relay", target)
		if err != nil || relay == nil || relay["epoch"] != epoch {
			return nil, err
		}
		relay["expires"] = Now() + 30
		if stop {
			relay["expires"] = 0
		}
		return nil, tx.Put("relay", target, relay)
	})
	return err
}
