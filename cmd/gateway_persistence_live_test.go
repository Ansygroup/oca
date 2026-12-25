// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build live

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ansy/oca/internal/config"
	"ansy/oca/internal/managedgateway"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandbox"
)

// TestLiveGatewayRestartPreservesSandbox is intentionally excluded from the
// normal suite. It creates real Docker/OpenShell resources, waits beyond the
// upstream orphan grace period, and destroys only its temporary-HOME gateway.
// Run it with:
//
//	NOCA_LIVE_PERSISTENCE_CANARY=1 AWS_ENV=1 \
//	  go test -tags live ./cmd -run TestLiveGatewayRestartPreservesSandbox -v -timeout 12m
func TestLiveGatewayRestartPreservesSandbox(t *testing.T) {
	if os.Getenv("NOCA_LIVE_PERSISTENCE_CANARY") != "1" {
		t.Skip("set NOCA_LIVE_PERSISTENCE_CANARY=1 to run the destructive isolated Docker canary")
	}
	if strings.TrimSpace(os.Getenv("DOCKER_HOST")) == "" {
		t.Fatal("DOCKER_HOST must be an absolute Unix endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
	defer cancel()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AWS_ENV", "1")

	if out, err := dockerCanaryCommand(ctx, "image", "inspect", "noca-agent:latest"); err != nil {
		t.Fatalf("pre-pull noca-agent:latest before running the canary: %v: %s", err, out)
	}
	if err := runGatewayStart(ctx, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cleanupCancel()
		_ = runGatewayDestroy(cleanupCtx, &bytes.Buffer{}, true)
	})
	if err := runSandboxCreate(ctx, &bytes.Buffer{}, &bytes.Buffer{}, sandboxCreateFlags{}); err != nil {
		t.Fatal(err)
	}
	records, err := sandbox.NewStore(config.SandboxesPath()).ListSandboxes()
	if err != nil || len(records) != 1 {
		t.Fatalf("sandbox records = %#v, error = %v", records, err)
	}
	want := records[0]
	containerID := oneSandboxContainerID(t, ctx, want.ID)
	manifest, err := managedgateway.Load()
	if err != nil {
		t.Fatal(err)
	}
	assertOneDatabaseUser(t, ctx, manifest.DatabasePath)

	if err := runGatewayStop(ctx, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manifest.DatabasePath); err != nil {
		t.Fatalf("database disappeared while stopped: %v", err)
	}
	records, err = sandbox.NewStore(config.SandboxesPath()).ListSandboxes()
	if err != nil || len(records) != 1 || records[0].OpenShellObjectID != want.OpenShellObjectID {
		t.Fatalf("local sandbox identity changed while stopped: %#v, %v", records, err)
	}

	if err := runGatewayStart(ctx, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	waitForSameSandbox(t, ctx, manifest, want)
	assertOneDatabaseUser(t, ctx, manifest.DatabasePath)

	t.Log("waiting 305 seconds beyond OpenShell's orphan grace period")
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(305 * time.Second):
	}
	waitForSameSandbox(t, ctx, manifest, want)
	if got := oneSandboxContainerID(t, ctx, want.ID); got != containerID {
		t.Fatalf("sandbox container changed across restart: got %s, want %s", got, containerID)
	}
	assertOneDatabaseUser(t, ctx, manifest.DatabasePath)
}

func waitForSameSandbox(t *testing.T, ctx context.Context, manifest managedgateway.Manifest, want sandbox.Record) {
	t.Helper()
	runtime, err := openshell.ResolveRuntimeWithWriters(&bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		result, runErr := runtime.Run(ctx, "--gateway", manifest.Name, "--gateway-endpoint", manifest.Endpoint, "--workspace", want.Workspace, "sandbox", "get", want.ID, "--output", "json")
		if runErr == nil {
			var live struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				Phase string `json:"phase"`
			}
			if json.Unmarshal([]byte(result.Stdout), &live) == nil && live.ID == want.OpenShellObjectID && live.Name == want.ID && strings.EqualFold(live.Phase, "ready") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("sandbox %s did not return Ready with object ID %s: %v", want.ID, want.OpenShellObjectID, runErr)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

func oneSandboxContainerID(t *testing.T, ctx context.Context, sandboxName string) string {
	t.Helper()
	out, err := dockerCanaryCommand(ctx, "container", "ls", "--all", "--filter", "name="+sandboxName, "--format", "{{.ID}}")
	if err != nil {
		t.Fatalf("inspect sandbox container: %v: %s", err, out)
	}
	ids := strings.Fields(out)
	if len(ids) != 1 {
		t.Fatalf("containers matching sandbox %s = %q, want exactly one", sandboxName, out)
	}
	return ids[0]
}

func assertOneDatabaseUser(t *testing.T, ctx context.Context, databasePath string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "lsof", "-nP", "-t", "--", databasePath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("inspect database users: %v: %s", err, out)
	}
	if pids := strings.Fields(string(out)); len(pids) != 1 {
		t.Fatalf("database users = %v, want one", pids)
	}
}

func dockerCanaryCommand(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
