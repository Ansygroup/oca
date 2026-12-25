// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// A persistent remote interpreter owns the OS lock and executes every command
// in an operation, including both halves of restart.
func (i RemoteServiceInstaller) lockServices(ctx context.Context, client sshClient, platform string) (RemoteServiceInstaller, func(), error) {
	if i.LockServices != nil {
		return i.LockServices(ctx, client, platform, i)
	}
	command, err := i.serviceLockCommand(ctx, client, platform)
	if err != nil {
		return i, nil, err
	}
	stream, err := openServiceLockStream(client, command, platform)
	if err != nil {
		return i, nil, err
	}
	go func() {
		select {
		case <-ctx.Done():
			stream.close()
		case <-stream.done:
		}
	}()
	if err = stream.awaitReady(ctx); err != nil {
		stream.close()
		return i, nil, fmt.Errorf("acquire VM service lock: %w", err)
	}
	i.RunCommand = stream.run
	return i, stream.release, nil
}

func (i RemoteServiceInstaller) serviceLockCommand(ctx context.Context, client sshClient, platform string) (string, error) {
	if isMacOSServicePlatform(platform) {
		return shellCommandPrefix + shellQuote(macOSServiceLockScript), nil
	}
	if strings.TrimSpace(platform) != "windows" {
		return shellCommandPrefix + shellQuote(linuxServiceLockScript), nil
	}
	if i.local {
		return encodedPowerShellCommand(windowsServiceLockScript), nil
	}
	// Run in the default PowerShell shell itself to avoid native pipeline input buffering.
	parent, err := i.runCommand()(ctx, client, encodedPowerShellCommand(`$p = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $PID); (Get-Process -Id $p.ParentProcessId).ProcessName`))
	if err != nil {
		return "", fmt.Errorf("detect Windows SSH shell: %w", err)
	}
	name := strings.TrimSpace(parent)
	if strings.EqualFold(name, "powershell") || strings.EqualFold(name, "pwsh") {
		return "& ([ScriptBlock]::Create([Text.Encoding]::Unicode.GetString([Convert]::FromBase64String('" + encodePowerShellCommand(windowsServiceLockScript) + "'))))", nil
	}
	return encodedPowerShellCommand(windowsServiceLockScript), nil
}

type serviceLockStream struct {
	session interface {
		Wait() error
		Close() error
	}
	stdin  io.WriteCloser
	reader *bufio.Reader
	ending string
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
}

func openServiceLockStream(client sshClient, command, platform string) (*serviceLockStream, error) {
	if _, ok := client.(localServiceClient); ok {
		return openLocalServiceLockStream(command, platform)
	}
	raw, ok := client.(interface{ rawClient() *ssh.Client })
	if !ok {
		return nil, fmt.Errorf("service locking requires an SSH streaming session")
	}
	session, err := raw.rawClient().NewSession()
	if err != nil {
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	session.Stderr = io.Discard
	if err = session.Start(command); err != nil {
		_ = session.Close()
		return nil, err
	}
	ending := "\n"
	if strings.TrimSpace(platform) == "windows" {
		ending = "\r\n"
	}
	return &serviceLockStream{session: session, stdin: stdin, reader: bufio.NewReader(stdout), ending: ending, done: make(chan struct{})}, nil
}

func (s *serviceLockStream) close() {
	s.once.Do(func() { close(s.done); _ = s.stdin.Close(); _ = s.session.Close() })
}

func (s *serviceLockStream) awaitReady(ctx context.Context) error {
	ready := make(chan error, 1)
	go func() {
		line, err := s.reader.ReadString('\n')
		if err == nil && strings.TrimSpace(line) != "NOCA_LOCKED" {
			err = fmt.Errorf("%s", strings.TrimSpace(line))
		}
		ready <- err
	}()
	select {
	case err := <-ready:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second):
		return fmt.Errorf("timed out acquiring VM service lock")
	}
}

func (s *serviceLockStream) exchange(command string) (string, error) {
	if _, err := fmt.Fprint(s.stdin, base64.StdEncoding.EncodeToString([]byte(command))+s.ending); err != nil {
		return "", err
	}
	line, err := s.reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	body, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	if err != nil {
		return "", fmt.Errorf("invalid lock response: %w", err)
	}
	code, err := s.reader.ReadString('\n')
	if err == nil && strings.TrimSpace(code) != "0" {
		err = fmt.Errorf("remote command exited with status %s", strings.TrimSpace(code))
	}
	return string(body), err
}

func (s *serviceLockStream) run(ctx context.Context, _ sshClient, command string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	go func() { out, err := s.exchange(command); ch <- result{out, err} }()
	select {
	case r := <-ch:
		return r.out, r.err
	case <-ctx.Done():
		s.close()
		<-ch
		return "", ctx.Err()
	}
}

// EOF lets the remote runner finish cleanup before we close the SSH channel.
func (s *serviceLockStream) release() {
	_ = s.stdin.Close()
	wait := make(chan error, 1)
	go func() { wait <- s.session.Wait() }()
	select {
	case <-wait:
	case <-time.After(10 * time.Second):
	}
	s.close()
}

const linuxServiceLockScript = `set -eu
command -v flock >/dev/null || { echo 'flock is required for service lifecycle locking'; exit 1; }
lock=/tmp/noca-service-lifecycle.lock
[ ! -L "$lock" ] || { echo 'service lock path must not be a symbolic link'; exit 1; }
umask 000
exec 9>>"$lock"
flock -n 9 || { echo 'another service operation is in progress'; exit 75; }
umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT TERM HUP
printf 'NOCA_LOCKED\n'
while IFS= read -r encoded; do
 printf '%s' "$encoded" | base64 -d > "$work/command"
 code=0
 sh "$work/command" 9>&- < /dev/null > "$work/output" 2>&1 || code=$?
 base64 < "$work/output" | tr -d '\r\n'
 printf '\n%s\n' "$code"
done
`

// The launch gate closes the small race between a delegated scheduled launcher
// checking the owner's event and that owner releasing its mutation mutex.
const windowsServiceLockScript = `$ErrorActionPreference = 'Stop'
$mutex = New-Object System.Threading.Mutex($false, 'Global\NOCAServiceMutation')
$owned = $false
$lease = $null
$gate = $null
try {
 try { $owned = $mutex.WaitOne(0) } catch [System.Threading.AbandonedMutexException] { $owned = $true }
 if (-not $owned) { [Console]::WriteLine('another service operation is in progress'); exit 75 }
 # A delegated launcher can outlive a forcibly terminated owner. Its launch
 # gate must also be free before a new mutation is admitted.
 $startupGate = New-Object System.Threading.Mutex($false, 'Global\NOCAServiceLaunch')
 $startupOwned = $false
 try { $startupOwned = $startupGate.WaitOne(0) } catch [System.Threading.AbandonedMutexException] { $startupOwned = $true }
 if (-not $startupOwned) {
  $startupGate.Dispose()
  $mutex.ReleaseMutex(); $owned = $false
  [Console]::WriteLine('another service operation is in progress'); exit 75
 }
 $startupGate.ReleaseMutex(); $startupGate.Dispose()
 $env:NOCA_SERVICE_LOCK_OWNER = [Guid]::NewGuid().ToString('N')
 $lease = New-Object System.Threading.EventWaitHandle($false, [System.Threading.EventResetMode]::ManualReset, ('Global\NOCAServiceOwner-' + $env:NOCA_SERVICE_LOCK_OWNER))
 # Windows PowerShell ConsoleStream can block on SSH pipes. Read the OS handle
 # directly, as PowerShell's SSH remoting transport does (PowerShell issue 14478).
 Add-Type -TypeDefinition 'using System; using System.Runtime.InteropServices; public static class NOCAStandardInput { [DllImport("kernel32.dll")] public static extern IntPtr GetStdHandle(int kind); }'
 $inputHandle = New-Object Microsoft.Win32.SafeHandles.SafeFileHandle([NOCAStandardInput]::GetStdHandle(-10), $false)
 $inputStream = New-Object System.IO.FileStream($inputHandle, [System.IO.FileAccess]::Read)
 $inputReader = New-Object System.IO.StreamReader($inputStream)
 [Console]::WriteLine('NOCA_LOCKED')
 while ($null -ne ($line = $inputReader.ReadLine())) {
  $command = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line))
  $info = New-Object System.Diagnostics.ProcessStartInfo
  $info.FileName = 'cmd.exe'
  $info.Arguments = '/d /s /c "' + $command + '"'
  # Bypass cmd.exe's 8191-character limit for encoded observation scripts.
  if ($command -match '(?is)^powershell(?:\.exe)?\s+(.+)$') {
   $info.FileName = 'powershell.exe'
   $info.Arguments = $Matches[1]
  }
  $info.UseShellExecute = $false
  $info.CreateNoWindow = $true
  $info.RedirectStandardOutput = $true
  $info.RedirectStandardError = $true
  $info.RedirectStandardInput = $true
  $process = New-Object System.Diagnostics.Process
  $process.StartInfo = $info
  [void]$process.Start()
  $process.StandardInput.Close()
  $out = $process.StandardOutput.ReadToEndAsync()
  $err = $process.StandardError.ReadToEndAsync()
  $process.WaitForExit()
  $result = $out.Result
  if ($process.ExitCode -ne 0) { $result += $err.Result }
  [Console]::WriteLine([Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($result)))
  [Console]::WriteLine([string]$process.ExitCode)
  $process.Dispose()
 }
} finally {
 if ($null -ne $lease) { $lease.Dispose() }
 if ($owned) {
  $gate = New-Object System.Threading.Mutex($false, 'Global\NOCAServiceLaunch')
  try { [void]$gate.WaitOne() } catch [System.Threading.AbandonedMutexException] {}
  $mutex.ReleaseMutex()
  $gate.ReleaseMutex()
  $gate.Dispose()
 }
 $mutex.Dispose()
}
`

const windowsLauncherLockScript = `$ErrorActionPreference = 'Stop'
$launchGate = New-Object System.Threading.Mutex($false, 'Global\NOCAServiceLaunch')
$launchOwned = $false
try { $launchOwned = $launchGate.WaitOne(0) } catch [System.Threading.AbandonedMutexException] { $launchOwned = $true }
if (-not $launchOwned) { $launchGate.Dispose(); exit 0 }
$mutationMutex = $null
$mutationOwned = $false
try {
 $delegated = $false
 if ($LockOwner -match '^[a-f0-9]{32}$') {
  try { $ownerEvent = [System.Threading.EventWaitHandle]::OpenExisting('Global\NOCAServiceOwner-' + $LockOwner); $delegated = $true; $ownerEvent.Dispose() } catch {}
 }
 if (-not $delegated) {
  $mutationMutex = New-Object System.Threading.Mutex($false, 'Global\NOCAServiceMutation')
  try { $mutationOwned = $mutationMutex.WaitOne(0) } catch [System.Threading.AbandonedMutexException] { $mutationOwned = $true }
  if (-not $mutationOwned) { exit 0 }
  # Ignore a stale task left behind by another installed version.
  $markerPath = Join-Path (Split-Path $PSScriptRoot -Parent) 'active-stage.json'
  if (Test-Path -LiteralPath $markerPath) {
   $marker = Get-Content -LiteralPath $markerPath -Raw | ConvertFrom-Json
   if ([IO.Path]::GetFullPath($marker.path) -ne [IO.Path]::GetFullPath($PSScriptRoot)) { exit 0 }
  }
 }
 # Readiness can be temporarily unavailable while the desktop is locked. Do not
 # relaunch a bundle whose processes already pass authenticated liveness.
 $token = (Get-Content -LiteralPath (Join-Path $PSScriptRoot 'service-auth-token') | Where-Object { $_.Trim() } | Select-Object -Last 1).Trim()
 $allLive = $true
 foreach ($port in 8000,8001,8002) {
  $path = if ($port -eq 8000) { '/health/live' } else { '/health' }
  try {
   & curl.exe -fsS --max-time 5 --ssl-no-revoke --cacert (Join-Path $PSScriptRoot 'service-tls\ca.pem') -H ('Authorization: Bearer ' + $token) ('https://127.0.0.1:' + $port + $path) 2>$null | Out-Null
   if ($LASTEXITCODE -ne 0) { $allLive = $false }
  } catch { $allLive = $false }
 }
 if ($allLive) { exit 0 }
`
