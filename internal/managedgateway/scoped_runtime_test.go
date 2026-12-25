// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
)

type quietCommandRuntime struct {
	recordingCommandRuntime
}

func (r *quietCommandRuntime) RunQuiet(_ context.Context, args ...string) (openshell.Result, error) {
	r.calls = append(r.calls, append([]string(nil), args...))
	return openshell.Result{Stderr: "sandbox not found"}, errors.New("exit status 1")
}

func TestDeletionPollingPreservesManagedScope(t *testing.T) {
	base := &quietCommandRuntime{}
	scoped, err := NewScopedRuntime(base, Manifest{Name: "owned", Endpoint: "https://127.0.0.1:18080"}, "other")
	if err != nil {
		t.Fatal(err)
	}
	bound := &BoundRuntime{scoped: scoped}
	for _, runner := range []openshell.CommandRunner{scoped, bound} {
		base.calls = nil
		err := openshell.WaitSandboxDeletion(t.Context(), runner, openshell.Result{Stdout: "deletion accepted; cleanup is pending"}, "one")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"--gateway", "owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "other", "sandbox", "get", "one", "--output", "json"}
		if !reflect.DeepEqual(base.calls, [][]string{want}) {
			t.Fatalf("poll lost managed scope: %v", base.calls)
		}
	}
	if _, err := scoped.RunQuiet(t.Context(), "--workspace", "wrong", "sandbox", "get", "one"); err == nil {
		t.Fatal("quiet command accepted conflicting workspace")
	}
}

type recordingCommandRuntime struct {
	calls [][]string
}

type inputCommandRuntime struct {
	recordingCommandRuntime
	input string
}

func (r *inputCommandRuntime) RunWithInput(_ context.Context, input io.Reader, args ...string) (openshell.Result, error) {
	data, err := io.ReadAll(input)
	if err != nil {
		return openshell.Result{}, err
	}
	r.input = string(data)
	r.calls = append(r.calls, append([]string(nil), args...))
	return openshell.Result{Stdout: "delivered"}, nil
}

func TestPrivateStdinDeliveryPreservesManagedScope(t *testing.T) {
	base := &inputCommandRuntime{}
	scoped, err := NewScopedRuntime(base, Manifest{Name: "owned", Endpoint: "https://127.0.0.1:18080"}, "other")
	if err != nil {
		t.Fatal(err)
	}
	bound := &BoundRuntime{scoped: scoped}
	for _, runner := range []interface {
		RunWithInput(context.Context, io.Reader, ...string) (openshell.Result, error)
	}{scoped, bound} {
		base.calls = nil
		args := []string{"sandbox", "exec", "one", "--no-tty", "--", "tool", "--workspace", "workload"}
		if _, err := runner.RunWithInput(t.Context(), strings.NewReader("synthetic-secret"), args...); err != nil {
			t.Fatal(err)
		}
		want := append([]string{"--gateway", "owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "other"}, args...)
		if !reflect.DeepEqual(base.calls, [][]string{want}) || base.input != "synthetic-secret" {
			t.Fatalf("private delivery lost its scope or input: %q", base.calls)
		}
		if _, err := runner.RunWithInput(t.Context(), strings.NewReader("synthetic-secret"), "--workspace", "wrong", "sandbox", "exec", "one"); err == nil || len(base.calls) != 1 {
			t.Fatal("conflicting scope reached the input transport")
		}
	}
}

func TestPrivateStdinDeliveryRequiresStreamingRuntime(t *testing.T) {
	base := &recordingCommandRuntime{}
	scoped, err := NewScopedRuntime(base, Manifest{Name: "owned", Endpoint: "https://127.0.0.1:18080"}, "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scoped.RunWithInput(t.Context(), strings.NewReader("synthetic-secret"), "sandbox", "exec", "one"); err == nil || len(base.calls) != 0 {
		t.Fatal("runtime without streaming support admitted private input")
	}
}

func (r *recordingCommandRuntime) Run(_ context.Context, args ...string) (openshell.Result, error) {
	r.calls = append(r.calls, append([]string(nil), args...))
	return openshell.Result{Stdout: "ok"}, nil
}

func TestScopedRuntimeAddsManagedGatewayAndWorkspace(t *testing.T) {
	base := &recordingCommandRuntime{}
	runtime, err := NewScopedRuntime(base, Manifest{Name: "noca-owned", Endpoint: "https://127.0.0.1:18080"}, "other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Run(t.Context(), "sandbox", "get", "one"); err != nil {
		t.Fatal(err)
	}
	want := []string{"--gateway", "noca-owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "other", "sandbox", "get", "one"}
	if !reflect.DeepEqual(base.calls, [][]string{want}) {
		t.Fatalf("calls = %#v, want %#v", base.calls, [][]string{want})
	}
}

func TestScopedRuntimePreservesWorkloadScopeArguments(t *testing.T) {
	base := &recordingCommandRuntime{}
	runtime, err := NewScopedRuntime(base, Manifest{Name: "noca-owned", Endpoint: "https://127.0.0.1:18080"}, "default")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"sandbox", "exec", "one", "--", "tool", "--workspace", "workload-dir", "--gateway=workload-gateway", "--gateway-endpoint", "http://workload"}
	if _, err := runtime.Run(t.Context(), args...); err != nil {
		t.Fatal(err)
	}
	want := append([]string{"--gateway", "noca-owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "default"}, args...)
	if !reflect.DeepEqual(base.calls[0], want) {
		t.Fatalf("workload arguments changed: got %q, want %q", base.calls[0], want)
	}
}

func TestScopedRuntimeDeduplicatesMatchingExplicitScope(t *testing.T) {
	base := &recordingCommandRuntime{}
	runtime, err := NewScopedRuntime(base, Manifest{Name: "noca-owned", Endpoint: "https://127.0.0.1:18080"}, "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Run(t.Context(),
		"--gateway", "noca-owned",
		"--gateway-endpoint", "https://127.0.0.1:18080",
		"--workspace", "default",
		"--gateway", "noca-owned",
		"--gateway-endpoint", "https://127.0.0.1:18080",
		"sandbox", "list",
	); err != nil {
		t.Fatal(err)
	}
	want := []string{"--gateway", "noca-owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "default", "sandbox", "list"}
	if !reflect.DeepEqual(base.calls[0], want) {
		t.Fatalf("call = %#v, want %#v", base.calls[0], want)
	}
}

func TestScopedRuntimeConsumesMatchingInlineScope(t *testing.T) {
	base := &recordingCommandRuntime{}
	runtime, err := NewScopedRuntime(base, Manifest{Name: "noca-owned", Endpoint: "https://127.0.0.1:18080"}, "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Run(t.Context(),
		"--gateway=noca-owned",
		"--gateway-endpoint=https://127.0.0.1:18080",
		"--workspace=default",
		"--workspace-label=keep",
		"sandbox", "list",
	); err != nil {
		t.Fatal(err)
	}
	want := []string{"--gateway", "noca-owned", "--gateway-endpoint", "https://127.0.0.1:18080", "--workspace", "default", "--workspace-label=keep", "sandbox", "list"}
	if !reflect.DeepEqual(base.calls[0], want) {
		t.Fatalf("call = %#v, want %#v", base.calls[0], want)
	}
}

func TestScopedRuntimeRejectsConflictingOrIncompleteScope(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "incomplete", args: []string{"--gateway", "noca-owned", "status"}, want: "incomplete gateway scope"},
		{name: "empty inline", args: []string{"--gateway=", "status"}, want: "requires a non-empty value"},
		{name: "external", args: []string{"--gateway", "external", "--gateway-endpoint", "https://external", "status"}, want: "conflicts with the managed manifest"},
		{name: "workspace", args: []string{"--workspace", "other", "sandbox", "list"}, want: "conflicts with the managed sandbox record"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := &recordingCommandRuntime{}
			runtime, err := NewScopedRuntime(base, Manifest{Name: "noca-owned", Endpoint: "https://127.0.0.1:18080"}, "default")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runtime.Run(t.Context(), tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run() error = %v, want %q", err, tc.want)
			}
			if len(base.calls) != 0 {
				t.Fatalf("base runtime was called: %#v", base.calls)
			}
		})
	}
}
