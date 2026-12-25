// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxpkg_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ansy/oca/internal/harnesscli"
	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
	"ansy/oca/internal/systemcmd"
)

// Opt-in only: needs Docker, Cosign, private registry access, and apt/pip access
// for the derived image build. No gateway, VM, provider, or model call is made.
func TestLiveSignedAgentSandboxBuildAndNativeProtocol(t *testing.T) {
	if os.Getenv("NOCA_RUN_SIGNED_AGENT_SMOKE") != "1" {
		t.Skip("set NOCA_RUN_SIGNED_AGENT_SMOKE=1 to run the Docker smoke test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	manager := sandboxpkg.NewManager()
	ref, err := manager.VerifyBaseImage(ctx, sandboxpkg.DefaultSandboxBaseImage, nil)
	if err != nil {
		t.Fatal(err)
	}
	docker, err := systemcmd.DockerPath()
	if err != nil {
		t.Fatal(err)
	}
	image := "noca-cli-signed-smoke:" + time.Now().Format("20060102150405")
	buildSignedSmokeImage(t, ctx, docker, image, ref)
	container := "noca-cli-signed-smoke-" + time.Now().Format("20060102150405")
	t.Cleanup(func() { _ = exec.Command(docker, "rm", "--force", container).Run() })
	smokeDocker(t, ctx, docker, "run", "--detach", "--network", "none", "--pull", "never", "--name", container, "--entrypoint", "sleep", image, "infinity")
	assertSmokeNonRoot(t, ctx, docker, container)
	smokeDocker(t, ctx, docker, "exec", container, "/usr/local/bin/noca-agent", "--config", "/app/config/config.toml", "config", "--check")
	fixture := `from pathlib import Path; from noca_agent.store import Store; s=Store(Path('/app/.noca_runs'),create=True); s.create_task('smoke-task','offline inspection','parallel')`
	smokeDocker(t, ctx, docker, "exec", container, "python3", "-c", fixture)
	client := &harnesscli.Client{Runtime: smokeAgentRunner{docker: docker, container: container}, AgentRuntime: sandboxpkg.RuntimeNative}
	assertLiveAgentProtocol(t, ctx, client)
}

func assertSmokeNonRoot(t *testing.T, ctx context.Context, docker, container string) {
	t.Helper()
	output, err := exec.CommandContext(ctx, docker, "exec", container, "id", "-u").CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) == "0" {
		t.Fatalf("sandbox must run as non-root: %s, %v", output, err)
	}
}

func buildSignedSmokeImage(t *testing.T, ctx context.Context, docker, image, ref string) {
	t.Helper()
	files, err := sandboxpkg.EmbeddedFiles(sandboxpkg.PackageConfig{BaseImage: ref, AgentRuntime: sandboxpkg.RuntimeNative})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = exec.Command(docker, "image", "rm", image).Run() })
	smokeDocker(t, ctx, docker, "build", "--tag", image, dir)
}

func smokeDocker(t *testing.T, ctx context.Context, docker string, args ...string) {
	t.Helper()
	output, err := exec.CommandContext(ctx, docker, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, output)
	}
}

type smokeAgentRunner struct{ docker, container string }

func (r smokeAgentRunner) Run(ctx context.Context, args ...string) (openshell.Result, error) {
	for i, arg := range args {
		if arg == "--" {
			output, err := exec.CommandContext(ctx, r.docker, append([]string{"exec", r.container}, args[i+1:]...)...).CombinedOutput()
			return openshell.Result{Stdout: string(output)}, err
		}
	}
	return openshell.Result{}, nil
}

func assertLiveAgentProtocol(t *testing.T, ctx context.Context, client *harnesscli.Client) {
	t.Helper()
	raw, err := client.List(ctx, "smoke", "")
	if err != nil || !strings.Contains(string(raw), `"task_id":"smoke-task"`) {
		t.Fatalf("list = %s, %v", raw, err)
	}
	if err := client.Pause(ctx, "smoke", "smoke-task", ""); err != nil {
		t.Fatal(err)
	}
	assertLiveTaskState(t, ctx, client, "paused")
	if err := client.Stop(ctx, "smoke", "smoke-task", ""); err != nil {
		t.Fatal(err)
	}
	assertLiveTaskState(t, ctx, client, "stopped")
	if _, err := client.Result(ctx, "smoke", "smoke-task", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Events(ctx, "smoke", "smoke-task", 0, ""); err != nil {
		t.Fatal(err)
	}
}

func assertLiveTaskState(t *testing.T, ctx context.Context, client *harnesscli.Client, want string) {
	t.Helper()
	raw, err := client.Status(ctx, "smoke", "smoke-task", "")
	if err != nil {
		t.Fatal(err)
	}
	var task map[string]any
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	if task["state"] != want {
		t.Fatalf("status = %s; want %s", raw, want)
	}
}
