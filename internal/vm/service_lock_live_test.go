// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var liveTestHome, _ = os.UserHomeDir()

// Explicit opt-in: these tests stop and restart the requested real VM.
// NOCA_LIFECYCLE_TEST_VM=<registry name> go test ./internal/vm -run TestLiveServiceLifecycle -v
func TestLiveServiceLifecycle(t *testing.T) {
	id := os.Getenv("NOCA_LIFECYCLE_TEST_VM")
	if id == "" {
		t.Skip("set NOCA_LIFECYCLE_TEST_VM to authorize a live lifecycle test")
	}
	t.Setenv("HOME", liveTestHome)
	home := liveTestHome
	store := NewStore(filepath.Join(home, ".noca", "vms.yaml"))
	v, e := store.Get(id)
	if e != nil {
		t.Fatal(e)
	}
	opts := ServiceLifecycleOptions{ServiceAuthToken: v.ServiceAuthToken, SecureCredentials: store.Secrets != nil, Connection: SSHConnectionInfo{Host: v.Address, Port: v.Port, Username: v.Username, Password: v.Password}, Platform: v.ServicePlatform}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	i := NewRemoteServiceInstaller()
	status, e := i.ObserveServices(ctx, opts)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("baseline: %s", status.State)
	c, e := i.connect(ctx, opts.Connection)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = c.Close() }()
	stage := status.ActiveStage

	before := liveCredentialDigest(t, ctx, i, c, opts, stage)
	liveCheckLockContention(t, ctx, i, c, opts)
	liveCheckOwnerCancellation(t, ctx, i, c, opts)
	liveCheckCommandCancellation(t, ctx, i, c, opts)
	if os.Getenv("NOCA_LIFECYCLE_LOCK_ONLY") == "1" {
		return
	}
	// Always attempt recovery if a later assertion fails after stop.
	defer func() {
		recoverCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		s, e := i.StartServices(recoverCtx, opts)
		if e != nil {
			t.Errorf("final recovery: %s %v", s.State, e)
		}
	}()
	liveCheckLifecycleSequence(t, ctx, i, opts, v)
	liveCheckForcedStop(t, ctx, i, c, opts, v)
	if after := liveCredentialDigest(t, ctx, i, c, opts, stage); after != before {
		t.Error("remote credentials changed")
	}
	current, e := store.Get(id)
	if e != nil || current.ServiceAuthToken != v.ServiceAuthToken {
		t.Error("local service token changed")
	}
	t.Log("remote token/PEM digests and local token unchanged")
	liveCheckHealthyRetry(t, ctx, i, c, opts, stage)
}

func liveClientHealth(t *testing.T, v Record) {
	t.Helper()
	b, e := os.ReadFile(ServiceTLSCAPath(v.ID))
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		t.Fatal("invalid local CA")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 10 * time.Second}
	for _, probe := range []struct{ port, path string }{{"8000", "/health/live"}, {"8000", "/health/ready"}, {"8001", "/health"}, {"8002", "/health"}} {
		url := "https://" + net.JoinHostPort(v.Address, probe.port) + probe.path
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+v.ServiceAuthToken)
		r, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		_, copyErr := io.Copy(io.Discard, r.Body)
		closeErr := r.Body.Close()
		if copyErr != nil {
			t.Fatal(copyErr)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if r.StatusCode != 200 {
			t.Fatalf("client health %s: %d", url, r.StatusCode)
		}
	}
	// Do not print credentials or PEM contents in test output.
	t.Logf("client HTTPS: all four health checks pass (CA %x)", sha256.Sum256(b))
}

func TestLiveServiceAPISmoke(t *testing.T) {
	v := liveTestRecord(t)
	var e error
	ca, e := os.ReadFile(ServiceTLSCAPath(v.ID))
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 30 * time.Second}
	request := func(port, method, path, body string) []byte {
		return liveAPIRequest(t, client, v, port, method, path, body)
	}
	for _, port := range []string{"8000", "8001", "8002"} {
		b := request(port, "GET", "/openapi.json", "")
		var schema struct {
			Paths map[string]any `json:"paths"`
		}
		if e := json.Unmarshal(b, &schema); e != nil {
			t.Fatal(e)
		}
		for path := range schema.Paths {
			if strings.Contains(path, "screenshot") || strings.Contains(path, "working-directory") || strings.Contains(path, "initiate") || strings.Contains(path, "cleanup") {
				t.Logf("available %s %s", port, path)
			}
		}
	}
	request("8002", "GET", "/command/working-directory", "")
	request("8002", "POST", "/command/execute", `{"command":"echo lifecycle-smoke-ok","timeout":10}`)
	b := request("8001", "POST", "/session/initiate", `{}`)
	var session struct {
		ID string `json:"session_id"`
	}
	if e := json.Unmarshal(b, &session); e != nil || session.ID == "" {
		t.Fatal("browser session response missing ID")
	}
	payload, _ := json.Marshal(map[string]string{"session_id": session.ID})
	defer request("8001", "POST", "/session/cleanup", string(payload))
	request("8001", "POST", "/state/get_current_state", string(payload))
	request("8000", "GET", "/screenshot/", "")
}

func TestLiveWindowsRetry(t *testing.T) {
	v := liveTestRecord(t)
	var e error
	if v.ServicePlatform != "windows" {
		t.Skip("Windows retry test")
	}
	i := NewRemoteServiceInstaller()
	opts := ServiceLifecycleOptions{Connection: SSHConnectionInfo{Host: v.Address, Port: v.Port, Username: v.Username, Password: v.Password}, Platform: v.ServicePlatform}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, e := i.connect(ctx, opts.Connection)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = c.Close() }()
	before, e := i.ObserveServices(ctx, opts)
	if e != nil || before.State != ServiceStateRunning {
		t.Fatalf("baseline: %s %v", before.State, e)
	}
	locked, release, e := i.lockServices(ctx, c, opts.Platform)
	if e != nil {
		t.Fatal(e)
	}
	task := windowsScheduledTaskName(before.Version)
	// Arm a future retry, then ensure idempotent start removes it. Cleanup also
	// runs on failure so this test cannot leave an unintended future launch.
	defer func() {
		_, _ = i.runCommand()(context.Background(), c, windowsScheduledTaskClearRetryCommand(before.ActiveStage, task))
	}()
	_, e = locked.runCommand()(ctx, c, encodedPowerShellCommand(fmt.Sprintf(`$ErrorActionPreference='Stop'; $trigger=New-ScheduledTaskTrigger -Once -At ((Get-Date).AddMinutes(10)); Set-ScheduledTask -TaskName %s -Trigger $trigger | Out-Null`, powershellSingleQuote(task))))
	release()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = i.StartServices(ctx, opts); e != nil {
		t.Fatal(e)
	}
	out, e := i.runCommand()(ctx, c, encodedPowerShellCommand(fmt.Sprintf(`$t=Get-ScheduledTask -TaskName %s; @($t.Triggers | Where-Object { $null -ne $_ }).Count`, powershellSingleQuote(task))))
	if e != nil || strings.TrimSpace(out) != "0" {
		t.Fatalf("retry not cleared: %q %v", out, e)
	}
	wrapper := fmt.Sprintf(`powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File %s -LockOwner 00000000000000000000000000000000`, powershellDoubleQuote(before.ActiveStage+"/noca-launch.ps1"))
	// A retry must neither bypass another owner nor relaunch an already-live VM.
	_, release, e = i.lockServices(ctx, c, opts.Platform)
	if e != nil {
		t.Fatal(e)
	}
	out, e = i.runCommand()(ctx, c, wrapper)
	release()
	if e != nil {
		t.Fatalf("retry under competing lock: %v %s", e, out)
	}
	out, e = i.runCommand()(ctx, c, wrapper)
	if e != nil {
		t.Fatalf("retry on healthy bundle: %v %s", e, out)
	}
	after, e := i.ObserveServices(ctx, opts)
	if e != nil {
		t.Fatal(e)
	}
	assertLiveServicePIDs(t, before, after)
	liveClientHealth(t, v)
	t.Log("armed retry cleared by idempotent start; competing/expired-owner retries preserved every service PID")
}

func liveCredentialDigest(t *testing.T, ctx context.Context, i RemoteServiceInstaller, c sshClient, opts ServiceLifecycleOptions, stage string) string {
	t.Helper()
	cmd := shellCommandPrefix + shellQuote(fmt.Sprintf("cd %s && sha256sum service-auth-token service-tls/*.pem", shellQuote(stage)))
	if opts.Platform == "windows" {
		cmd = encodedPowerShellCommand(fmt.Sprintf(`Get-FileHash -Algorithm SHA256 -LiteralPath %s,%s,%s,%s | Select-Object Path,Hash | ConvertTo-Json -Compress`, powershellSingleQuote(stage+"/service-auth-token"), powershellSingleQuote(stage+"/service-tls/ca.pem"), powershellSingleQuote(stage+"/service-tls/server-cert.pem"), powershellSingleQuote(stage+"/service-tls/server-key.pem")))
	}
	out, e := i.runCommand()(ctx, c, cmd)
	if e != nil {
		t.Fatal(e)
	}
	return out
}

func liveCheckLockContention(t *testing.T, ctx context.Context, i RemoteServiceInstaller, c sshClient, opts ServiceLifecycleOptions) {
	t.Helper()
	// A held lock blocks every mutator while status remains available.
	locked, release, e := i.lockServices(ctx, c, opts.Platform)
	if e != nil {
		t.Fatal(e)
	}
	for _, op := range []struct {
		name string
		fn   func(context.Context, ServiceLifecycleOptions) (ServiceLifecycleStatus, error)
	}{{"start", i.StartServices}, {"stop", i.StopServices}, {"restart", i.RestartServices}} {
		begin := time.Now()
		_, err := op.fn(ctx, opts)
		if err == nil || !strings.Contains(err.Error(), "another service operation") {
			release()
			t.Fatalf("%s did not reject contention: %v", op.name, err)
		}
		t.Logf("%s rejected while locked (%s)", op.name, time.Since(begin).Round(time.Millisecond))
	}
	t.Log("checking status with lock held")
	if _, e = i.ObserveServices(ctx, opts); e != nil {
		release()
		t.Fatal(e)
	}
	t.Log("checking locked command channel")
	// Exercise the actual framed command channel and nonzero exit handling.
	commandCtx, commandCancel := context.WithTimeout(ctx, 20*time.Second)
	defer commandCancel()
	if out, e := locked.runCommand()(commandCtx, c, "echo lock-channel-ok"); e != nil || !strings.Contains(out, "lock-channel-ok") {
		release()
		t.Fatalf("lock command channel: %q %v", out, e)
	}
	if _, e := locked.runCommand()(ctx, c, "exit 7"); e == nil {
		release()
		t.Fatal("lost remote exit status")
	}
	release()

}

func liveCheckOwnerCancellation(t *testing.T, ctx context.Context, i RemoteServiceInstaller, c sshClient, opts ServiceLifecycleOptions) {
	t.Helper()
	canceledCtx, cancelOwner := context.WithCancel(ctx)
	_, closeOwner, err := i.lockServices(canceledCtx, c, opts.Platform)
	if err != nil {
		t.Fatal(err)
	}
	cancelOwner()
	deadline := time.Now().Add(12 * time.Second)
	for {
		_, unlock, err := i.lockServices(ctx, c, opts.Platform)
		if err == nil {
			unlock()
			break
		}
		if time.Now().After(deadline) {
			closeOwner()
			t.Fatalf("lock remained after cancellation: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	closeOwner()
	t.Log("canceled owner released the VM lock")

}

func liveCheckCommandCancellation(t *testing.T, ctx context.Context, i RemoteServiceInstaller, c sshClient, opts ServiceLifecycleOptions) {
	t.Helper()
	interrupted, releaseInterrupted, err := i.lockServices(ctx, c, opts.Platform)
	if err != nil {
		t.Fatal(err)
	}
	slowCommand := "sleep 2"
	if opts.Platform == "windows" {
		slowCommand = encodedPowerShellCommand("Start-Sleep -Seconds 2")
	}
	interruptCtx, interrupt := context.WithTimeout(ctx, 200*time.Millisecond)
	_, err = interrupted.runCommand()(interruptCtx, c, slowCommand)
	interrupt()
	releaseInterrupted()
	if err == nil {
		t.Fatal("command cancellation was ignored")
	}
	_, unlockAfterInterrupt, err := i.lockServices(ctx, c, opts.Platform)
	if err != nil {
		t.Fatalf("lock stuck after in-flight cancellation: %v", err)
	}
	unlockAfterInterrupt()
	t.Log("in-flight command cancellation released the VM lock")

}

func liveCheckLifecycleSequence(t *testing.T, ctx context.Context, i RemoteServiceInstaller, opts ServiceLifecycleOptions, v Record) {
	t.Helper()
	for _, op := range []struct {
		name, want string
		fn         func(context.Context, ServiceLifecycleOptions) (ServiceLifecycleStatus, error)
	}{{"start-idempotent", "running", i.StartServices}, {"restart", "running", i.RestartServices}, {"stop", "stopped", i.StopServices}, {"stop-idempotent", "stopped", i.StopServices}, {"start", "running", i.StartServices}, {"restart-again", "running", i.RestartServices}} {
		begin := time.Now()
		s, e := op.fn(ctx, opts)
		if e != nil || string(s.State) != op.want {
			t.Fatalf("%s: state=%s err=%v", op.name, s.State, e)
		}
		t.Logf("%s: %s (%s)", op.name, s.State, time.Since(begin).Round(time.Millisecond))
		if s.State == ServiceStateRunning {
			liveClientHealth(t, v)
		}
	}

}

func liveCheckForcedStop(t *testing.T, ctx context.Context, i RemoteServiceInstaller, c sshClient, opts ServiceLifecycleOptions, v Record) {
	t.Helper()
	if opts.Platform != "windows" {
		current, err := i.ObserveServices(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		// Suspend an owned process so SIGTERM cannot complete: exercise SIGKILL
		// and the new post-kill drain wait with a real listener.
		_, err = i.runCommand()(ctx, c, fmt.Sprintf("kill -STOP %d", current.Services[0].ProcessID))
		if err != nil {
			t.Fatal(err)
		}
		stopped, err := i.StopServices(ctx, opts)
		if err != nil || stopped.State != ServiceStateStopped {
			t.Fatalf("forced stop: %s %v", stopped.State, err)
		}
		started, err := i.StartServices(ctx, opts)
		if err != nil || started.State != ServiceStateRunning {
			t.Fatalf("recovery from forced stop: %s %v", started.State, err)
		}
		liveClientHealth(t, v)
		t.Log("suspended computer service: forced termination and restart passed")
	}

}

func liveCheckHealthyRetry(t *testing.T, ctx context.Context, i RemoteServiceInstaller, c sshClient, opts ServiceLifecycleOptions, stage string) {
	t.Helper()
	if opts.Platform == "windows" {
		out, e := i.runCommand()(ctx, c, encodedPowerShellCommand(fmt.Sprintf(`$t = Get-ScheduledTask -TaskName %s; @($t.Triggers | Where-Object { $null -ne $_ }).Count`, powershellSingleQuote(windowsScheduledTaskName(stageVersion(stage))))))
		if e != nil || strings.TrimSpace(out) != "0" {
			t.Fatalf("pending retry remains: %q %v", out, e)
		}
		// Execute the wrapper with an expired delegation token: it must lock and
		// recognize the already-live bundle without changing any service PID.
		pre, e := i.ObserveServices(ctx, opts)
		if e != nil {
			t.Fatal(e)
		}
		out, e = i.runCommand()(ctx, c, fmt.Sprintf(`powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File %s -LockOwner 00000000000000000000000000000000`, powershellDoubleQuote(stage+"/noca-launch.ps1")))
		if e != nil {
			t.Fatalf("healthy retry: %s %v", out, e)
		}
		post, e := i.ObserveServices(ctx, opts)
		if e != nil {
			t.Fatal(e)
		}
		for n := range pre.Services {
			if pre.Services[n].ProcessID != post.Services[n].ProcessID {
				t.Error("retry relaunched healthy service")
			}
		}
		t.Log("Windows: no pending retry; expired-owner retry preserved all service PIDs")
	}
}

func liveAPIRequest(t *testing.T, client *http.Client, v Record, port, method, path, body string) []byte {
	t.Helper()
	req, e := http.NewRequest(method, "https://"+net.JoinHostPort(v.Address, port)+path, strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Authorization", "Bearer "+v.ServiceAuthToken)
	req.Header.Set("Content-Type", "application/json")
	r, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = r.Body.Close() }()
	b, e := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if e != nil {
		t.Fatal(e)
	}
	if r.StatusCode != 200 {
		t.Fatalf("%s %s:%s: HTTP %d", method, port, path, r.StatusCode)
	}
	t.Logf("%s %s:%s: HTTP %d, %d bytes", method, port, path, r.StatusCode, len(b))
	return b
}

func assertLiveServicePIDs(t *testing.T, before, after ServiceLifecycleStatus) {
	t.Helper()
	for n := range before.Services {
		if before.Services[n].ProcessID != after.Services[n].ProcessID {
			t.Fatal("retry changed service PID")
		}
	}
}

func liveTestRecord(t *testing.T) Record {
	t.Helper()
	id := os.Getenv("NOCA_LIFECYCLE_TEST_VM")
	if id == "" {
		t.Skip("live VM opt in")
	}
	t.Setenv("HOME", liveTestHome)
	v, err := NewStore(filepath.Join(liveTestHome, ".noca", "vms.yaml")).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
