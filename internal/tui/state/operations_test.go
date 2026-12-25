// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"strings"
	"testing"
)

func TestDecodeOperationJSONSkipsProgressLines(t *testing.T) {
	var out struct {
		OK bool `json:"ok"`
	}
	result := OperationResult{Output: []byte("progress: creating sandbox\n{\"ok\":true}\n")}

	if err := decodeOperationJSON(result, &out, Operation{ID: "sandbox.create"}); err != nil {
		t.Fatalf("decodeOperationJSON() error = %v", err)
	}
	if !out.OK {
		t.Fatalf("decoded OK = false, want true")
	}
}

func TestVMAddOperationSendsPasswordViaStdinNotArgv(t *testing.T) {
	op, err := vmAddOperation(VMAddRequest{
		Kind:     "byovm",
		Name:     "vm-live",
		Host:     "10.0.0.5",
		Port:     22,
		User:     "ubuntu",
		Password: "  ssh-secret  ",
		OS:       "windows",
	})
	if err != nil {
		t.Fatalf("vmAddOperation() error = %v", err)
	}

	args := strings.Join(op.Args, " ")
	if strings.Contains(args, "ssh-secret") || strings.Contains(args, "--password ") {
		t.Fatalf("vm add args should not expose password: %q", args)
	}
	if !strings.Contains(args, "--password-stdin") {
		t.Fatalf("vm add args should request stdin password input: %q", args)
	}
	if op.Stdin != "  ssh-secret  \n" {
		t.Fatalf("vm add stdin = %q, want password with surrounding spaces plus newline", op.Stdin)
	}
}
