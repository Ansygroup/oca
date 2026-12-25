// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestMacOSPlatformAndArchive(t *testing.T) {
	for _, tc := range []struct{ arch, platform string }{{"arm64", "macos-arm64"}, {"x86_64", "macos-x86_64"}} {
		t.Run(tc.arch, func(t *testing.T) {
			detector := SSHPlatformDetector{
				Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
					return &fakeSSHClient{}, nil
				},
				RunCommand: func(_ context.Context, _ sshClient, command string) (string, error) {
					switch command {
					case "uname -s":
						return "Darwin\n", nil
					case "uname -m":
						return tc.arch + "\n", nil
					}
					return "", fmt.Errorf("unexpected command: %s", command)
				},
			}
			platform, err := detector.Detect(context.Background(), SSHConnectionInfo{})
			if err != nil || platform != tc.platform {
				t.Fatalf("Detect = %q, %v", platform, err)
			}
			archive, err := serviceArchiveFileName(platform, "0.0.0-dev-macos")
			if err != nil || archive != "noca-controllers-"+tc.platform+"-v0.0.0-dev-macos.tar.gz" {
				t.Fatalf("archive = %q, %v", archive, err)
			}
		})
	}
}

func TestMacOSInstallPlanUsesUserSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell syntax validation")
	}
	installer := RemoteServiceInstaller{RunCommand: func(_ context.Context, _ sshClient, command string) (string, error) {
		if command != `printf '%s' "$HOME/.noca/services"` {
			t.Fatalf("unexpected probe: %s", command)
		}
		return "/Users/test user/.noca/services", nil
	}}
	opts := InstallOptions{Package: ServicePackageRef{Platform: macOSARM64ServicePlatform, Version: "0.0.0-dev-macos", FileName: "mac.tar.gz"}, ServiceAuthToken: "test-token"}
	stage, archive, create, extract, auth, setup, launch, verify, err := installer.buildPlan(context.Background(), &fakeSSHClient{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stage != "/Users/test user/.noca/services/0.0.0-dev-macos" || archive != stage+"/mac.tar.gz" {
		t.Fatal(stage, archive)
	}
	if setup != "" || !strings.Contains(launch, "run_macos.sh") || !strings.Contains(verify, "status") {
		t.Fatal(setup, launch, verify)
	}
	assertMacOSPlanCommands(t, create, extract, auth, launch, verify)
	opts.Package.Version = "../escape"
	if _, _, _, _, _, _, _, _, err := installer.buildPlan(context.Background(), &fakeSSHClient{}, opts); err == nil {
		t.Fatal("accepted escaping stage")
	}
}

func TestMacOSObservationUsesNativeProcessOwnership(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell syntax validation")
	}
	command := posixServiceObservationCommand("/Users/test user/.noca/services/1", true)
	if strings.Contains(command, "/proc/") || !strings.Contains(command, "-o comm=") {
		t.Fatal(command)
	}
	if output, err := exec.Command("/bin/sh", "-n", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("invalid observation: %s: %v", output, err)
	}
}

// Opt-in read-only qualification against the actual native packaged services.
func TestMacOSLiveObservation(t *testing.T) {
	stage := os.Getenv("NOCA_MACOS_LIVE_STAGE")
	if runtime.GOOS != "darwin" || stage == "" {
		t.Skip("set NOCA_MACOS_LIVE_STAGE for native qualification")
	}
	output, err := exec.Command("/bin/sh", "-c", posixServiceObservationCommand(stage, true)).CombinedOutput()
	if err != nil {
		t.Fatalf("native observation: %s: %v", output, err)
	}
	status, err := parseLinuxServiceObservation(string(output))
	if err != nil {
		t.Fatal(err)
	}
	if status.State != ServiceStateRunning && status.State != ServiceStateDegraded {
		t.Fatalf("unexpected native state: %+v", status)
	}
	for _, service := range status.Services {
		if !service.Owned || !service.Live || !service.Listening {
			t.Fatalf("native ownership/HTTPS failure: %+v", service)
		}
	}
	t.Logf("native services: %s", status.State)
}

func TestMacOSLockSerializesAndReleasesOnEOF(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS base64 flags")
	}
	root := filepath.Join(t.TempDir(), "services with spaces")
	script := strings.ReplaceAll(macOSServiceLockScript, `root="$HOME/.noca/services"`, "root="+shellQuote(root))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	in, err := first.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := first.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = first.Process.Kill() })
	reader := bufio.NewReader(out)
	line, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "NOCA_LOCKED" {
		t.Fatalf("lock: %q, %v", line, err)
	}
	second := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	if output, err := second.CombinedOutput(); err == nil || !strings.Contains(string(output), "another service operation") {
		t.Fatalf("concurrent lock accepted: %s, %v", output, err)
	}
	if _, err := fmt.Fprintln(in, base64.StdEncoding.EncodeToString([]byte("printf mac-lock-ok"))); err != nil {
		t.Fatal(err)
	}
	assertMacOSLockResponse(t, reader)
	_ = in.Close()
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".lifecycle-lock")); !os.IsNotExist(err) {
		t.Fatalf("lock not released: %v", err)
	}
}

func TestMacOSActiveStageRejectsForeignPath(t *testing.T) {
	installer := RemoteServiceInstaller{RunCommand: func(_ context.Context, _ sshClient, command string) (string, error) {
		if strings.HasPrefix(command, "printf") {
			return "/Users/test/.noca/services", nil
		}
		return `{"version":"1","path":"/tmp/foreign/1"}`, nil
	}}
	if _, err := installer.existingServiceStage(context.Background(), &fakeSSHClient{}, macOSARM64ServicePlatform); err == nil {
		t.Fatal("accepted foreign stage")
	}
}

func assertMacOSPlanCommands(t *testing.T, commands ...string) {
	t.Helper()
	for _, command := range commands {
		for _, forbidden := range []string{"sudo", "/opt/", "DISPLAY=", "systemctl", "flock"} {
			if strings.Contains(command, forbidden) {
				t.Fatalf("Linux behavior in Mac plan: %s", command)
			}
		}
		if output, err := exec.Command("/bin/sh", "-n", "-c", command).CombinedOutput(); err != nil {
			t.Fatalf("invalid shell: %s: %v", output, err)
		}
	}
}

func assertMacOSLockResponse(t *testing.T, reader *bufio.Reader) {
	t.Helper()
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	if err != nil || string(decoded) != "mac-lock-ok" {
		t.Fatalf("response: %q, %v", decoded, err)
	}
	line, err = reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "0" {
		t.Fatalf("exit: %q, %v", line, err)
	}
}
