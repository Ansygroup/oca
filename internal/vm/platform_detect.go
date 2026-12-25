// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

type SSHConnectionInfo struct {
	Local    bool // Execute on this host; Host is only the advertised service address.
	Host     string
	Port     int
	Username string
	Password string
}

type PlatformDetector interface {
	Detect(context.Context, SSHConnectionInfo) (string, error)
}

type SSHPlatformDetector struct {
	Dial       sshDialFunc
	RunCommand func(context.Context, sshClient, string) (string, error)
}

func (d SSHPlatformDetector) Detect(ctx context.Context, conn SSHConnectionInfo) (string, error) {
	if conn.Local {
		return localServicePlatform()
	}
	if ctx == nil {
		ctx = context.Background()
	}

	client, err := d.dial()(ctx, "tcp", targetAddress(conn.Host, conn.Port), &ssh.ClientConfig{
		User:              conn.Username,
		Auth:              passwordAuthMethods(conn.Password),
		HostKeyCallback:   managedHostKeyCallback(),
		HostKeyAlgorithms: ManagedHostKeyAlgorithms(conn.Host, conn.Port),
	})
	if err != nil {
		return "", fmt.Errorf("connect for platform detection: %w", err)
	}
	defer func() {
		_ = client.Close()
	}()

	run := d.runCommand()

	kernel, kernelErr := run(ctx, client, "uname -s")
	if kernelErr == nil && strings.EqualFold(strings.TrimSpace(kernel), "Darwin") {
		return detectRemoteMacOSPlatform(ctx, client, run)
	}
	if kernelErr == nil && strings.EqualFold(strings.TrimSpace(kernel), "Linux") {
		arch, err := run(ctx, client, "uname -m")
		if err != nil {
			return "", fmt.Errorf("detect linux architecture: %w", err)
		}
		switch strings.ToLower(strings.TrimSpace(arch)) {
		case "x86_64", "amd64":
			return "linux-x86_64", nil
		case "aarch64", "arm64":
			return "linux-arm64", nil
		default:
			return "", fmt.Errorf("unsupported linux architecture %q", strings.TrimSpace(arch))
		}
	}

	for _, command := range []string{
		`cmd /c ver`,
		`%SystemRoot%\System32\cmd.exe /c ver`,
	} {
		if version, err := run(ctx, client, command); err == nil && strings.Contains(strings.ToLower(version), "windows") {
			return "windows", nil
		}
	}

	return "", fmt.Errorf("unsupported target platform")
}

func (d SSHPlatformDetector) dial() sshDialFunc {
	if d.Dial != nil {
		return d.Dial
	}
	return SSHValidator{}.dial()
}

func (d SSHPlatformDetector) runCommand() func(context.Context, sshClient, string) (string, error) {
	if d.RunCommand != nil {
		return d.RunCommand
	}
	return runSSHCommand
}

func detectRemoteMacOSPlatform(ctx context.Context, client sshClient, run func(context.Context, sshClient, string) (string, error)) (string, error) {
	arch, err := run(ctx, client, "uname -m")
	if err != nil {
		return "", fmt.Errorf("detect macOS architecture: %w", err)
	}
	switch strings.TrimSpace(arch) {
	case "arm64", "aarch64":
		return macOSARM64ServicePlatform, nil
	case "x86_64", "amd64":
		return macOSX8664ServicePlatform, nil
	default:
		return "", fmt.Errorf("unsupported macOS architecture %q", strings.TrimSpace(arch))
	}
}
