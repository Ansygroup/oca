// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package openshell

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type inventoryRunner func(context.Context, ...string) (Result, error)

func (run inventoryRunner) Run(ctx context.Context, args ...string) (Result, error) {
	return run(ctx, args...)
}

func TestInventoryFollowsOpaqueTokenAfterShortPage(t *testing.T) {
	calls := 0
	run := inventoryRunner(func(_ context.Context, args ...string) (Result, error) {
		calls++
		if !reflect.DeepEqual(args[:2], []string{"--gateway", "owned"}) {
			t.Fatalf("lost scope: %v", args)
		}
		if calls == 1 {
			return Result{Stdout: `{"sandboxes":[{"id":"one"}],"next_page_token":"opaque +/= token"}`}, nil
		}
		if args[len(args)-2] != "--page-token" || args[len(args)-1] != "opaque +/= token" {
			t.Fatalf("token altered: %v", args)
		}
		return Result{Stdout: `{"sandboxes":[{"id":"two"}],"next_page_token":""}`}, nil
	})
	result, err := ListSandboxes(t.Context(), run, "--gateway", "owned")
	if err != nil {
		t.Fatal(err)
	}
	var page struct{ Sandboxes []struct{ ID string } }
	if err := json.Unmarshal([]byte(result.Stdout), &page); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(page.Sandboxes) != 2 || page.Sandboxes[1].ID != "two" {
		t.Fatalf("incomplete inventory: %s", result.Stdout)
	}
}

func TestInventoryRejectsMalformedEnvelopeAndRepeatedToken(t *testing.T) {
	for _, output := range []string{`[]`, `{}`, `{"sandboxes":null}`, `{"sandboxes":[],"next_page_token":"again"}`} {
		t.Run(output, func(t *testing.T) {
			calls := 0
			run := inventoryRunner(func(context.Context, ...string) (Result, error) { calls++; return Result{Stdout: output}, nil })
			if _, err := ListSandboxes(t.Context(), run); err == nil {
				t.Fatal("invalid inventory accepted")
			}
			if calls > 2 {
				t.Fatal("repeated token did not terminate")
			}
		})
	}
}

func TestAcceptedDeletionWaitsUntilSandboxIsAbsent(t *testing.T) {
	calls := 0
	run := inventoryRunner(func(_ context.Context, args ...string) (Result, error) {
		calls++
		if !reflect.DeepEqual(args, []string{"--workspace", "other", "sandbox", "get", "one", "--output", "json"}) {
			t.Fatalf("wrong deletion scope: %v", args)
		}
		if calls == 1 {
			return Result{Stdout: `{"name":"one","phase":"Deleting"}`}, nil
		}
		return Result{Stderr: `code: NotFound, message: "sandbox not found"`}, errors.New("exit status 1")
	})
	err := WaitSandboxDeletion(t.Context(), run, Result{Stdout: "Sandbox one deletion accepted; cleanup is pending"}, "one", "--workspace", "other")
	if err != nil || calls != 2 {
		t.Fatalf("deletion wait: calls=%d err=%v", calls, err)
	}
}

func TestDeletionDoesNotConfuseLocalMissingFilesWithMissingSandbox(t *testing.T) {
	run := inventoryRunner(func(context.Context, ...string) (Result, error) {
		return Result{Stderr: "TLS certificate file not found"}, errors.New("file not found")
	})
	err := WaitSandboxDeletion(t.Context(), run, Result{Stdout: "Sandbox one deletion accepted; cleanup is pending"}, "one")
	if err == nil || !strings.Contains(err.Error(), "verify sandbox deletion") {
		t.Fatalf("local failure treated as successful deletion: %v", err)
	}
}

func TestDeletionCancellationRetainsIncompleteResult(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	run := inventoryRunner(func(context.Context, ...string) (Result, error) { return Result{Stdout: `{"name":"one"}`}, nil })
	err := WaitSandboxDeletion(ctx, run, Result{Stdout: "Sandbox one deletion accepted; cleanup is pending"}, "one")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled deletion = %v", err)
	}
}
