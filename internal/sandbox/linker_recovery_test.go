// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxcfg"
	"ansy/oca/internal/sandboxpkg"
	"ansy/oca/internal/vm"
)

// Execute the real config scripts and CA copies against a temporary sandbox.
// Inject failures after mutations, including cancellation of the caller.
type recoveryRuntime struct {
	dir        string
	policy     *policyMemoryRuntime
	failStage  string
	failed     bool
	primary    error
	restoreErr error
	cancel     context.CancelFunc
}

func (r *recoveryRuntime) Run(ctx context.Context, args ...string) (openshell.Result, error) {
	if err := ctx.Err(); err != nil {
		return openshell.Result{}, err
	}
	if r.failed && r.restoreErr != nil {
		return openshell.Result{}, r.restoreErr
	}
	stage := "policy"
	var result openshell.Result
	var err error
	switch {
	case args[0] == "policy":
		result, err = r.policy.Run(ctx, args...)
	case args[1] == "upload":
		stage = "upload"
		var data []byte
		data, err = os.ReadFile(args[3])
		if err == nil {
			err = os.WriteFile(filepath.Join(r.dir, "ca.pem"), data, 0o600)
		}
	default:
		stage = "config"
		script := strings.ReplaceAll(args[len(args)-1], sandboxcfg.ConfigPath, filepath.Join(r.dir, "config.toml"))
		script = strings.ReplaceAll(script, sandboxcfg.ServiceTLSCAPath, filepath.Join(r.dir, "ca.pem"))
		var out []byte
		out, err = exec.CommandContext(ctx, "sh", "-c", script).CombinedOutput()
		result.Stdout = string(out)
	}
	if err == nil && !r.failed && r.failStage == stage {
		r.failed = true
		if r.cancel != nil {
			r.cancel()
		}
		return result, r.primary
	}
	return result, err
}

func recoveryFixture(t *testing.T, agentRuntime string) (*Linker, *recoveryRuntime) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	lite := agentRuntime == "lite"
	if lite {
		agentRuntime = sandboxpkg.RuntimeNative
	}
	files, err := sandboxpkg.EmbeddedFiles(sandboxpkg.PackageConfig{AgentRuntime: agentRuntime})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(files["config.toml"]), 0o640); err != nil {
		t.Fatal(err)
	}
	sandboxes := NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml"))
	vms := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := sandboxes.UpsertSandbox(Record{ID: "sandbox", AgentRuntime: agentRuntime, Lite: lite}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := vms.Upsert(vm.Record{ID: id, DisplayName: id, Address: "vm-" + id, ServiceTransport: vm.ServiceTransportHTTPS, ServiceAuthToken: "token-" + id}); err != nil {
			t.Fatal(err)
		}
		path := vm.ServiceTLSCAPath(id)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("CA-"+id), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recoveryRuntime{dir: dir, policy: &policyMemoryRuntime{policy: files["policy.yaml"]}, primary: errors.New("injected operation failure")}
	linker := NewLinker(sandboxes, vms, runtime)
	if _, err := linker.Link(t.Context(), "sandbox", "a"); err != nil {
		t.Fatal(err)
	}
	return linker, runtime
}

func TestRelinkRestoresCAAndConfigAfterMutationAndCancellation(t *testing.T) {
	for _, agentRuntime := range []string{sandboxpkg.RuntimeNative, "lite", sandboxpkg.RuntimeCodex} {
		for _, stage := range []string{"upload", "config"} {
			t.Run(agentRuntime+"/"+stage, func(t *testing.T) {
				testRelinkRecovery(t, agentRuntime, stage)
			})
		}
	}
}

func testRelinkRecovery(t *testing.T, agentRuntime, stage string) {
	t.Helper()
	linker, runtime := recoveryFixture(t, agentRuntime)
	configPath := filepath.Join(runtime.dir, "config.toml")
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	oldRecord, err := linker.Sandboxes.GetSandbox("sandbox")
	if err != nil {
		t.Fatal(err)
	}
	oldPolicy := runtime.policy.policy
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runtime.failStage, runtime.cancel = stage, cancel
	if _, err := linker.Link(ctx, "sandbox", "b"); !errors.Is(err, runtime.primary) || strings.Contains(err.Error(), "rollback sandbox link") {
		t.Fatalf("expected original failure with successful recovery: %v", err)
	}
	after, err := os.ReadFile(configPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("old config not restored: %s, %v", after, err)
	}
	ca, err := os.ReadFile(filepath.Join(runtime.dir, "ca.pem"))
	if err != nil || string(ca) != "CA-a" {
		t.Fatalf("old CA not restored: %s, %v", ca, err)
	}
	record, err := linker.Sandboxes.GetSandbox("sandbox")
	if err != nil || !reflect.DeepEqual(record, oldRecord) || runtime.policy.policy != oldPolicy {
		t.Fatalf("old link/policy not restored: %+v, %v", record, err)
	}
}

func TestUnlinkReportsRecoveryFailureAndRestoresRecord(t *testing.T) {
	for _, stage := range []string{"config", "policy"} {
		t.Run(stage, func(t *testing.T) {
			linker, runtime := recoveryFixture(t, sandboxpkg.RuntimeCodex)
			runtime.failStage = stage
			runtime.restoreErr = errors.New("CA restoration failed")
			_, err := linker.Unlink(t.Context(), "sandbox")
			if !errors.Is(err, runtime.primary) || !errors.Is(err, runtime.restoreErr) || !strings.Contains(err.Error(), "restore previous VM CA and service configuration") {
				t.Fatalf("missing original or recovery error: %v", err)
			}
			record, err := linker.Sandboxes.GetSandbox("sandbox")
			if err != nil || record.LinkedVM != "a" {
				t.Fatalf("record restoration was skipped after CA failure: %+v, %v", record, err)
			}
		})
	}
}
