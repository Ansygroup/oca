// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSSHPlatformDetectorDetectLinuxX8664(t *testing.T) {
	var commands []string
	detector := SSHPlatformDetector{
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			commands = append(commands, cmd)
			switch cmd {
			case "uname -s":
				return "Linux\n", nil
			case "uname -m":
				return "x86_64\n", nil
			default:
				return "", fmt.Errorf("unexpected command %q", cmd)
			}
		},
	}

	got, err := detector.Detect(context.Background(), SSHConnectionInfo{
		Host:     "10.0.0.20",
		Port:     22,
		Username: "ubuntu",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if got != "linux-x86_64" {
		t.Fatalf("Detect() = %q, want linux-x86_64", got)
	}
	if len(commands) != 2 {
		t.Fatalf("commands = %#v, want 2 linux probes", commands)
	}
}

func TestSSHPlatformDetectorDetectLinuxArm64(t *testing.T) {
	detector := SSHPlatformDetector{
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			switch cmd {
			case "uname -s":
				return "Linux\n", nil
			case "uname -m":
				return "aarch64\n", nil
			default:
				return "", fmt.Errorf("unexpected command %q", cmd)
			}
		},
	}

	got, err := detector.Detect(context.Background(), SSHConnectionInfo{
		Host:     "10.0.0.21",
		Port:     22,
		Username: "ubuntu",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if got != "linux-arm64" {
		t.Fatalf("Detect() = %q, want linux-arm64", got)
	}
}

func TestSSHPlatformDetectorDetectWindowsFallback(t *testing.T) {
	var commands []string
	detector := SSHPlatformDetector{
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			commands = append(commands, cmd)
			switch cmd {
			case "uname -s":
				return "", fmt.Errorf("not unix")
			case `cmd /c ver`:
				return "Microsoft Windows [Version 10.0.26100.1]\n", nil
			default:
				return "", fmt.Errorf("unexpected command %q", cmd)
			}
		},
	}

	got, err := detector.Detect(context.Background(), SSHConnectionInfo{
		Host:     "10.0.0.40",
		Port:     22,
		Username: "Administrator",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if got != "windows" {
		t.Fatalf("Detect() = %q, want windows", got)
	}
	if len(commands) != 2 {
		t.Fatalf("commands = %#v, want linux probe then windows fallback", commands)
	}
	if !strings.HasSuffix(commands[1], "ver") {
		t.Fatalf("commands = %#v, want windows version fallback probe", commands)
	}
}

func TestSSHPlatformDetectorDetectWindowsSystemRootCmdFallback(t *testing.T) {
	var commands []string
	detector := SSHPlatformDetector{
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			commands = append(commands, cmd)
			switch cmd {
			case "uname -s":
				return "", fmt.Errorf("not unix")
			case `cmd /c ver`:
				return "", fmt.Errorf("'ver\"' is not recognized as an internal or external command")
			case `%SystemRoot%\System32\cmd.exe /c ver`:
				return "Microsoft Windows [Version 10.0.22621.2134]\n", nil
			default:
				return "", fmt.Errorf("unexpected command %q", cmd)
			}
		},
	}

	got, err := detector.Detect(context.Background(), SSHConnectionInfo{
		Host:     "10.0.0.40",
		Port:     22,
		Username: "Administrator",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if got != "windows" {
		t.Fatalf("Detect() = %q, want windows", got)
	}
	if len(commands) != 3 {
		t.Fatalf("commands = %#v, want linux probe, cmd probe, and SystemRoot cmd probe", commands)
	}
}

func TestSSHPlatformDetectorRejectsUnsupportedTarget(t *testing.T) {
	detector := SSHPlatformDetector{
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			switch cmd {
			case "uname -s":
				return "FreeBSD\n", nil
			case `cmd /c ver`:
				return "", fmt.Errorf("unsupported")
			default:
				return "", fmt.Errorf("unexpected command %q", cmd)
			}
		},
	}

	_, err := detector.Detect(context.Background(), SSHConnectionInfo{
		Host:     "10.0.0.50",
		Port:     22,
		Username: "user",
		Password: "secret",
	})
	if err == nil {
		t.Fatal("Detect() error = nil, want unsupported target")
	}
	if !strings.Contains(err.Error(), "unsupported target platform") {
		t.Fatalf("Detect() error = %v, want unsupported target platform", err)
	}
}
