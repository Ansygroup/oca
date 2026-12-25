// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestBuildDesktopInstallScriptRequiresUsernameAndHome(t *testing.T) {
	_, err := BuildDesktopInstallScript(DesktopInstallOptions{})
	if err == nil {
		t.Fatal("BuildDesktopInstallScript() error = nil, want validation error")
	}
	if !strings.Contains(err.Error(), "username and home directory are required") {
		t.Fatalf("BuildDesktopInstallScript() error = %q, want validation message", err)
	}
}

func TestSSHDesktopProvisionerRejectsUnsupportedOS(t *testing.T) {
	provisioner := SSHDesktopProvisioner{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			return fakeSSHProvisionClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			if cmd != "cat /etc/os-release" {
				t.Fatalf("RunCommand() cmd = %q, want os-release probe", cmd)
			}
			return "ID=plan9\nVERSION_ID=1", nil
		},
	}

	_, err := provisioner.Provision(context.Background(), AddOptions{
		Address:  "10.0.0.10",
		Port:     22,
		Username: "ubuntu",
		Password: "ssh-secret",
	})
	if err == nil {
		t.Fatal("Provision() error = nil, want unsupported OS")
	}
	if !strings.Contains(err.Error(), "unsupported target OS") {
		t.Fatalf("Provision() error = %q, want unsupported OS message", err)
	}
}

func TestIsSupportedLinuxDesktopOSFamilies(t *testing.T) {
	tests := []struct {
		name      string
		release   string
		supported bool
	}{
		{name: "ubuntu", release: "ID=ubuntu\nVERSION_ID=24.04", supported: true},
		{name: "debian", release: "ID=debian\nVERSION_ID=12", supported: true},
		{name: "fedora", release: "ID=fedora\nVERSION_ID=40", supported: true},
		{name: "rhel like", release: "ID=rocky\nID_LIKE=\"rhel centos fedora\"\nVERSION_ID=9", supported: true},
		{name: "arch", release: "ID=arch", supported: true},
		{name: "manjaro like arch", release: "ID=manjaro\nID_LIKE=arch", supported: true},
		{name: "opensuse", release: "ID=opensuse-leap\nID_LIKE=\"suse opensuse\"", supported: true},
		{name: "unsupported", release: "ID=plan9", supported: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isSupportedLinuxDesktopOS(tt.release); got != tt.supported {
				t.Fatalf("isSupportedLinuxDesktopOS(%q) = %v, want %v", tt.release, got, tt.supported)
			}
		})
	}
}

func TestSSHDesktopProvisionerWrapsOSReleaseProbeFailureAsUnsupportedTarget(t *testing.T) {
	provisioner := SSHDesktopProvisioner{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			return fakeSSHProvisionClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			if cmd != "cat /etc/os-release" {
				t.Fatalf("RunCommand() cmd = %q, want os-release probe", cmd)
			}
			return "", fmt.Errorf("Process exited with status 1")
		},
	}

	_, err := provisioner.Provision(context.Background(), AddOptions{
		Address:  "10.0.0.10",
		Port:     22,
		Username: "ubuntu",
		Password: "ssh-secret",
	})
	if err == nil {
		t.Fatal("Provision() error = nil, want unsupported target error")
	}
	if !strings.Contains(err.Error(), "unsupported target OS") {
		t.Fatalf("Provision() error = %q, want unsupported target OS guidance", err)
	}
}

func TestSSHDesktopProvisionerReturnsDesktopMetadataAndUsesSudo(t *testing.T) {
	var commands []string
	var inputs []string
	provisioner := SSHDesktopProvisioner{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			if network != "tcp" {
				t.Fatalf("Dial() network = %q, want tcp", network)
			}
			if addr != "10.0.0.10:22" {
				t.Fatalf("Dial() addr = %q, want 10.0.0.10:22", addr)
			}
			if config.User != "ubuntu" {
				t.Fatalf("Dial() user = %q, want ubuntu", config.User)
			}
			return fakeSSHProvisionClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			commands = append(commands, cmd)
			if len(commands) == 1 {
				return "ID=debian\nVERSION_ID=12", nil
			}
			if len(commands) == 2 {
				return "/srv/users/ubuntu\n", nil
			}
			return "", nil
		},
		RunCommandWithStdin: func(_ context.Context, _ sshClient, cmd string, input io.Reader) (string, error) {
			commands = append(commands, cmd)
			data, err := io.ReadAll(input)
			inputs = append(inputs, string(data))
			return "", err
		},
	}

	result, err := provisioner.Provision(context.Background(), AddOptions{
		Address:  "10.0.0.10",
		Port:     22,
		Username: "ubuntu",
		Password: "ssh-secret",
	})
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	assertDesktopProvisionResult(t, result)
	assertSeparatedDesktopCommands(t, commands, inputs, result.DesktopPassword)
}

func assertSeparatedDesktopCommands(t *testing.T, commands, inputs []string, password string) {
	t.Helper()
	if len(commands) != 5 || len(inputs) != 3 {
		t.Fatalf("expected probe, home, install, credentials, startup; got %d commands, %d inputs", len(commands), len(inputs))
	}
	if !strings.Contains(commands[2], "sudo -S") || !strings.Contains(commands[2], "apt-get") || !strings.Contains(commands[2], "exec </dev/null") {
		t.Fatal("missing public installation or stdin isolation")
	}
	if commands[3] != "bash -s" || !strings.Contains(inputs[1], "credentials.sh") {
		t.Fatal("missing private credential setup")
	}
	if !strings.Contains(commands[4], "systemctl enable --now") {
		t.Fatal("missing public startup")
	}
	if strings.Contains(strings.Join(commands, " "), "ssh-secret") || strings.Contains(strings.Join(commands, " "), password) {
		t.Fatal("credentials in command arguments")
	}
	if inputs[0] != "ssh-secret\n" || inputs[2] != "ssh-secret\n" {
		t.Fatal("sudo password must use stdin")
	}

}

func assertDesktopProvisionResult(t *testing.T, result DesktopProvisionResult) {
	t.Helper()
	if result.OS != "debian-12" || result.DesktopType != "vnc" || result.DesktopHost != "10.0.0.10" || result.DesktopPort != defaultVNCPort || result.DesktopWebURL != "http://10.0.0.10:6080/vnc.html?autoconnect=true&resize=scale" {
		t.Fatalf("Provision() result = %#v, want VNC desktop metadata", result)
	}
	if got := len(result.DesktopPassword); got != defaultVNCPasswordLen {
		t.Fatalf("len(result.DesktopPassword) = %d, want %d", got, defaultVNCPasswordLen)
	}
}

func TestSSHDesktopProvisionerHonorsContextCancellationDuringDial(t *testing.T) {
	provisioner := SSHDesktopProvisioner{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := provisioner.Provision(ctx, AddOptions{
		Address:  "10.0.0.10",
		Port:     22,
		Username: "ubuntu",
		Password: "ssh-secret",
	})
	if err == nil {
		t.Fatal("Provision() error = nil, want context cancellation")
	}
	if !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("Provision() error = %v, want context cancellation", err)
	}
}

type fakeSSHProvisionClient struct{}

func (fakeSSHProvisionClient) Close() error { return nil }
func (fakeSSHProvisionClient) NewSession() (sshSession, error) {
	return nil, fmt.Errorf("unexpected NewSession call")
}
