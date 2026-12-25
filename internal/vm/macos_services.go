// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"path"
	"strings"
)

const (
	macOSARM64ServicePlatform = "macos-arm64"
	macOSX8664ServicePlatform = "macos-x86_64"
)

func isMacOSServicePlatform(platform string) bool {
	return strings.TrimSpace(platform) == macOSARM64ServicePlatform || strings.TrimSpace(platform) == macOSX8664ServicePlatform
}

// Mac services belong to the desktop user and run in that user's Aqua domain.
// No sudo, Linux host provisioning, X11, system daemon, or bundled browser.
func (i RemoteServiceInstaller) macOSServiceRoot(ctx context.Context, client sshClient) (string, error) {
	output, err := i.runCommand()(ctx, client, `printf '%s' "$HOME/.noca/services"`)
	if err != nil {
		return "", fmt.Errorf("resolve macOS services directory: %w", err)
	}
	root := strings.TrimSpace(output)
	if !path.IsAbs(root) || strings.ContainsAny(root, "\r\n\t") || path.Clean(root) != root || !strings.HasSuffix(root, "/.noca/services") {
		return "", fmt.Errorf("invalid macOS services directory %q", root)
	}
	return root, nil
}

func macOSServiceCommand(stage, action string) string {
	return shellCommandPrefix + shellQuote("set -eu\ncd "+shellQuote(stage)+"\nexec /bin/bash ./run_macos.sh "+shellQuote(action))
}

func macOSServiceStatusCommand() string {
	// Unlike Linux's legacy listener probe, require our active stage marker.
	// A developer's unrelated service on the same ports must not be adopted.
	return shellCommandPrefix + shellQuote(`set -eu
active=false
if [ -s "$HOME/.noca/services/active-stage.json" ]; then
 active=true
 for port in 8000 8001 8002; do
  if ! /usr/sbin/lsof -nP -iTCP:"$port" -sTCP:LISTEN -t >/dev/null 2>&1; then active=false; fi
 done
fi
printf 'NOCA_SERVICES_ACTIVE=%s\n' "$active"
`)
}

// macOS has no flock command. A private directory serializes SSH mutations.
// EOF and normal signals release it. A SIGKILL leaves an explicit stale lock
// for inspection rather than risking two concurrent service mutations.
const macOSServiceLockScript = `set -eu
umask 077
root="$HOME/.noca/services"
mkdir -p "$root"
lock="$root/.lifecycle-lock"
mkdir "$lock" 2>/dev/null || { echo 'another service operation is in progress (or a stale .lifecycle-lock remains)'; exit 75; }
work=$(mktemp -d)
trap 'rm -rf "$work"; rmdir "$lock"' EXIT
trap 'exit 130' INT TERM HUP
printf 'NOCA_LOCKED\n'
while IFS= read -r encoded; do
 printf '%s' "$encoded" | base64 -D > "$work/command"
 code=0
 /bin/sh "$work/command" < /dev/null > "$work/output" 2>&1 || code=$?
 base64 < "$work/output" | tr -d '\r\n'
 printf '\n%s\n' "$code"
done
`

func (i RemoteServiceInstaller) observeMacOSServices(ctx context.Context, client sshClient, stage string) (ServiceLifecycleStatus, error) {
	output, err := i.runCommand()(ctx, client, posixServiceObservationCommand(stage, true))
	if err != nil {
		return ServiceLifecycleStatus{}, remoteServiceCommandError("observe macOS services", stage, err, "status", output)
	}
	return parseLinuxServiceObservation(output)
}

func (i RemoteServiceInstaller) stopMacOSServices(ctx context.Context, client sshClient, stage string) error {
	output, err := i.runCommand()(ctx, client, macOSServiceCommand(stage, "stop"))
	if err != nil {
		return remoteServiceCommandError("stop macOS services", stage, err, "stop", output)
	}
	return nil
}

func (i RemoteServiceInstaller) buildMacOSPlan(ctx context.Context, client sshClient, opts InstallOptions) (string, string, string, string, string, string, string, string, error) {
	version, fileName := strings.TrimSpace(opts.Package.Version), strings.TrimSpace(opts.Package.FileName)
	root, err := i.macOSServiceRoot(ctx, client)
	if err != nil {
		return "", "", "", "", "", "", "", "", err
	}
	if err := validateServicePackageVersion(version); err != nil {
		return "", "", "", "", "", "", "", "", err
	}
	if path.Base(fileName) != fileName {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid service archive name")
	}
	stageDir := path.Join(root, version)
	remoteArchive := path.Join(stageDir, fileName)
	create := "umask 077; mkdir -p " + shellQuote(stageDir)
	extract := "tar -xzf " + shellQuote(remoteArchive) + " -C " + shellQuote(stageDir)
	return stageDir, remoteArchive, create, extract, linuxServiceAuthTokenCommand(stageDir, opts.ServiceAuthToken), "", macOSServiceCommand(stageDir, "start"), macOSServiceCommand(stageDir, "status"), nil
}
