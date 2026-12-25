// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestDesktopDiagnosticsPreserveFailureEvidence(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)
	cause := errors.New("exit status 100")
	output := "NOCA_DESKTOP_STAGE=chromium\n" + strings.Repeat("package progress\n", 30) + "Snap Store HTTP 408 downloading gnome-core26"
	var details []string
	err := reportDesktopProvision(context.Background(), output, cause, func(line string) { details = append(details, line) })
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "HTTP 408") || !strings.Contains(err.Error(), "exit status 100") {
		t.Fatalf("missing original failure: %v", err)
	}
	if strings.Contains(err.Error(), "NOCA_DESKTOP_STAGE=") || !strings.Contains(err.Error(), "Chromium installation") {
		t.Fatalf("expected bounded tail with identified stage: %v", err)
	}
	logPath := desktopFailureLogPath(t, err)
	contents, readErr := os.ReadFile(logPath)
	if readErr != nil || !strings.Contains(string(contents), output) {
		t.Fatalf("full evidence not preserved: %v", readErr)
	}
	info, statErr := os.Stat(logPath)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("log permissions = %v", info.Mode())
	}
	if !strings.Contains(strings.Join(details, "\n"), output) {
		t.Fatal("verbose details lost output")
	}
}

func desktopFailureLogPath(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected provisioning failure")
	}
	_, name, ok := strings.Cut(err.Error(), "Full provisioning log: ")
	if !ok {
		t.Fatalf("missing log path: %v", err)
	}
	return strings.TrimSpace(name)
}

func TestDesktopDiagnosticsLogFailurePreservesCause(t *testing.T) {
	tmpDir := filepath.Join(t.TempDir(), "missing")
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)
	err := reportDesktopProvision(context.Background(), "apt failed", context.Canceled, nil)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Could not save provisioning log") {
		t.Fatalf("lost original failure or log-write failure: %v", err)
	}
}

func TestMultipassPublicProvisionPreservesOutputAndExit(t *testing.T) {
	cause := errors.New("exit status 100")
	runner := &stdinCommandRunner{err: commandError{Output: "Snap Store HTTP 408", Err: cause}}
	client := &MultipassClient{Runner: runner}
	output, err := client.ExecProvisionScript(context.Background(), "test-vm", "apt-get update")
	if output != "Snap Store HTTP 408" || !errors.Is(err, cause) {
		t.Fatalf("lost diagnostics: %q, %v", output, err)
	}
	if runner.input != "apt-get update\n" {
		t.Fatal("script must use stdin")
	}
}

func TestPublicDesktopStdinDoesNotReachPackageCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash subprocess")
	}
	cmd := exec.Command("bash", "-c", desktopPublicStdinCommand)
	cmd.Stdin = strings.NewReader("cat\nprintf 'after-package-command'\n")
	output, err := cmd.CombinedOutput()
	if err != nil || string(output) != "after-package-command" {
		t.Fatalf("package command consumed script stdin: %q, %v", output, err)
	}
}

func TestSSHDesktopPublicScriptCannotReadSudoPassword(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash subprocess")
	}
	dir := t.TempDir()
	// Exercise both sudo policies: password consumed and NOPASSWD/cache hit.
	sudo := "#!/bin/sh\nshift 3\nif [ \"$TEST_SUDO_READ\" = yes ]; then IFS= read -r password; fi\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(sudo), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, consume := range []string{"yes", "no"} {
		t.Run(consume, func(t *testing.T) {
			t.Setenv("TEST_SUDO_READ", consume)
			var details []string
			p := SSHDesktopProvisioner{RunCommandWithStdin: func(ctx context.Context, _ sshClient, cmd string, input io.Reader) (string, error) {
				process := exec.CommandContext(ctx, "bash", "-c", cmd)
				process.Stdin = input
				output, err := process.CombinedOutput()
				return string(output), err
			}}
			opts := AddOptions{Password: "dummy-sudo-secret", Verbose: true, Progress: func(line string) { details = append(details, line) }}
			err := p.runPublicDesktopScript(context.Background(), nil, opts, "cat; echo package-diagnostic >&2")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(details, "\n"); got != "package-diagnostic" {
				t.Fatalf("unexpected public output: %q", got)
			}
		})
	}
}

func TestSSHDesktopFailuresRespectCredentialBoundary(t *testing.T) {
	for _, stage := range []string{"install", "credentials", "startup"} {
		t.Run(stage, func(t *testing.T) { testSSHDesktopFailure(t, stage) })
	}
}

func testSSHDesktopFailure(t *testing.T, stage string) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)
	const secret = "dummy-ssh-password"
	var details []string
	p := SSHDesktopProvisioner{
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return fakeSSHProvisionClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			if cmd == "cat /etc/os-release" {
				return "ID=ubuntu", nil
			}
			return "/home/ubuntu", nil
		},
		RunCommandWithStdin: func(_ context.Context, _ sshClient, cmd string, input io.Reader) (string, error) {
			if cmd == "bash -s" && stage == "credentials" {
				body, _ := io.ReadAll(input)
				// Simulate a shell echoing the entire credential-bearing wrapper.
				return string(body), errors.New(string(body))
			}
			if (stage == "install" && strings.Contains(cmd, "apt-get")) || (stage == "startup" && strings.Contains(cmd, "systemctl enable --now")) {
				return "underlying-package-or-service-error", errors.New("exit status 1")
			}
			return "public-success", nil
		},
	}
	_, err := p.Provision(context.Background(), AddOptions{Username: "ubuntu", Password: secret, Verbose: true, Progress: func(s string) { details = append(details, s) }})
	assertSSHDesktopFailure(t, err, strings.Join(details, "\n"), stage, secret)
}

func assertSSHDesktopFailure(t *testing.T, err error, details, stage, secret string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected failure")
	}
	all := details + err.Error()
	for _, forbidden := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret)), "credentials.sh"} {
		if strings.Contains(all, forbidden) {
			t.Fatal("credential wrapper leaked into diagnostics")
		}
	}
	if stage == "credentials" {
		if !strings.Contains(err.Error(), "VNC password setup failed") || strings.Contains(err.Error(), "Full provisioning log:") {
			t.Fatalf("unexpected private error: %v", err)
		}
		return
	}
	contents, readErr := os.ReadFile(desktopFailureLogPath(t, err))
	if readErr != nil || !strings.Contains(string(contents), "underlying-package-or-service-error") {
		t.Fatal("public failure lost evidence")
	}
}

type failingDesktopMultipass struct {
	fakeMultipass
	t *testing.T
}

func (m *failingDesktopMultipass) ExecProvisionScript(context.Context, string, string) (string, error) {
	return "NOCA_DESKTOP_STAGE=chromium\nSnap Store HTTP 408", errors.New("exit status 100")
}

func (m *failingDesktopMultipass) Delete(ctx context.Context, name string) error {
	logs, err := filepath.Glob(filepath.Join(os.TempDir(), "noca-desktop-*.log"))
	if err != nil || len(logs) != 1 {
		m.t.Fatal("failure log must exist before VM cleanup")
	}
	return m.fakeMultipass.Delete(ctx, name)
}

func TestManagerCreateKeepsDesktopFailureLogThroughCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)
	mp := &failingDesktopMultipass{t: t}
	manager := &Manager{
		Store:     NewFileStore(filepath.Join(t.TempDir(), "vms.yaml")),
		Multipass: mp, Validator: &fakeValidator{},
		IDGenerator: func() string { return "vm-diagnostic-test" },
	}
	_, err := manager.Create(context.Background(), CreateOptions{})
	logPath := desktopFailureLogPath(t, err)
	if !mp.deleteCalled {
		t.Fatal("expected failed VM cleanup")
	}
	contents, readErr := os.ReadFile(logPath)
	if readErr != nil || !strings.Contains(string(contents), "HTTP 408") {
		t.Fatal("cleanup lost failure evidence")
	}
}

func TestPrivateDesktopStagingCleansUpOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash subprocess")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "staged-path")
	sudo := "#!/bin/sh\nfor last; do :; done\nprintf '%s' \"$last\" > \"$TEST_STAGED_PATH\"\nexit 23\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(sudo), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_STAGED_PATH", marker)
	cmd := exec.Command("bash", "-s")
	cmd.Stdin = strings.NewReader(buildSudoProvisionCommand("dummy", "exit 0"))
	if err := cmd.Run(); err == nil {
		t.Fatal("expected sudo failure")
	}
	path, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(string(path))); !os.IsNotExist(err) {
		t.Fatalf("credential staging survived failure: %v", err)
	}
}

func TestPublicDesktopTrapReportsCommandAndExitStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash subprocess")
	}
	cmd := exec.Command("bash", "-s")
	cmd.Stdin = strings.NewReader(desktopPublicPreamble + "bash -c 'exit 37'\n")
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "Command failed (exit 37): bash -c 'exit 37'") {
		t.Fatalf("lost command failure: %s, %v", output, err)
	}
}

func TestDesktopWorkflowSeparatesCredentialsFromPublicScripts(t *testing.T) {
	const password = "distinctive-vnc-diagnostic-secret"
	mp := &fakeMultipass{}
	w := vmCreateWorkflow{
		manager: &Manager{Multipass: mp}, id: "test-vm", username: "ubuntu", vncPassword: password,
		progress: newCreateProgressReporter(nil),
	}
	if err := w.provisionDesktop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(mp.execs) != 3 {
		t.Fatalf("expected install, credentials, startup; got %d operations", len(mp.execs))
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(password))
	for _, index := range []int{0, 2} {
		if strings.Contains(mp.execs[index].Stdin, password) || strings.Contains(mp.execs[index].Stdin, encoded) {
			t.Fatal("password reached public script")
		}
	}
	if !strings.Contains(mp.execs[1].Stdin, encoded) || strings.Contains(mp.execs[1].Stdin, "systemctl") {
		t.Fatal("credential operation must contain only password setup")
	}
	if mp.execs[2].Stdin != desktopStartScript {
		t.Fatal("services must start after credentials are installed")
	}
}

func TestClonedDesktopPasswordRotationSeparatesRestart(t *testing.T) {
	mp := &fakeMultipass{}
	w := vmCreateWorkflow{
		manager: &Manager{Multipass: mp}, username: "ubuntu", vncPassword: "new-private-vnc-password",
		progress: newCreateProgressReporter(nil),
	}
	if err := w.configureVNCPassword(context.Background(), "clone"); err != nil {
		t.Fatal(err)
	}
	if len(mp.execs) != 2 {
		t.Fatalf("expected password setup then restart; got %d commands", len(mp.execs))
	}
	if strings.Contains(mp.execs[0].Stdin, "systemctl") || !strings.Contains(mp.execs[0].Stdin, "vncpasswd -f") {
		t.Fatal("credential operation mixed with startup")
	}
	if mp.execs[1].Stdin != desktopRestartScript {
		t.Fatal("missing public restart after password rotation")
	}
}
