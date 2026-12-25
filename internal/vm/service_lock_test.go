// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestLifecycleMutationRequiresLockBeforeReadingStage(t *testing.T) {
	for _, operation := range []string{"start", "stop", "restart"} {
		t.Run(operation, func(t *testing.T) {
			commands := []string{}
			i := lifecycleTestInstaller(t, &commands)
			i.LockServices = func(context.Context, sshClient, string, RemoteServiceInstaller) (RemoteServiceInstaller, func(), error) {
				return RemoteServiceInstaller{}, nil, errors.New("another service operation is in progress")
			}
			var err error
			switch operation {
			case "start":
				_, err = i.StartServices(context.Background(), windowsLifecycleOptions())
			case "stop":
				_, err = i.StopServices(context.Background(), windowsLifecycleOptions())
			case "restart":
				_, err = i.RestartServices(context.Background(), windowsLifecycleOptions())
			}
			if err == nil || !strings.Contains(err.Error(), "another service operation") {
				t.Fatalf("expected contention, got %v", err)
			}
			if len(commands) != 0 {
				t.Fatal("commands ran before acquiring lock")
			}
		})
	}
}

func TestRestartHoldsOneLockThroughVerification(t *testing.T) {
	commands := []string{}
	i := lifecycleTestInstaller(t, &commands, linuxActiveStageJSON(), linuxLifecycleStatus(ServiceStateRunning), "NOCA_SERVICES_STOPPED=true", linuxLifecycleStatus(ServiceStateStopped), linuxLifecycleStatus(ServiceStateStopped), "launched", "", linuxLifecycleStatus(ServiceStateRunning))
	acquired, released := 0, 0
	i.LockServices = func(_ context.Context, _ sshClient, _ string, locked RemoteServiceInstaller) (RemoteServiceInstaller, func(), error) {
		acquired++
		run := locked.RunCommand
		locked.RunCommand = func(ctx context.Context, c sshClient, cmd string) (string, error) {
			if released != 0 {
				t.Fatal("released before command completed")
			}
			return run(ctx, c, cmd)
		}
		return locked, func() { released++ }, nil
	}
	s, err := i.RestartServices(context.Background(), linuxLifecycleOptions(linuxARM64ServicePlatform))
	if err != nil || s.State != ServiceStateRunning {
		t.Fatalf("restart: %s %v", s.State, err)
	}
	if acquired != 1 || released != 1 {
		t.Fatalf("lock acquired=%d released=%d", acquired, released)
	}
}

func TestMutationReleasesLockOnObservationFailure(t *testing.T) {
	commands := []string{}
	i := lifecycleTestInstaller(t, &commands, "invalid marker")
	released := false
	i.LockServices = func(_ context.Context, _ sshClient, _ string, i RemoteServiceInstaller) (RemoteServiceInstaller, func(), error) {
		return i, func() { released = true }, nil
	}
	_, err := i.StopServices(context.Background(), windowsLifecycleOptions())
	if err == nil || !released {
		t.Fatalf("err=%v released=%t", err, released)
	}
}

func TestStatusDoesNotAcquireMutationLock(t *testing.T) {
	commands := []string{}
	i := lifecycleTestInstaller(t, &commands, activeStageJSON(), lifecycleStatusJSON(ServiceStateRunning))
	i.LockServices = func(context.Context, sshClient, string, RemoteServiceInstaller) (RemoteServiceInstaller, func(), error) {
		t.Fatal("status tried to acquire mutation lock")
		return RemoteServiceInstaller{}, nil, nil
	}
	if _, err := i.ObserveServices(context.Background(), windowsLifecycleOptions()); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsAlreadyRunningClearsRetry(t *testing.T) {
	commands := []string{}
	i := lifecycleTestInstaller(t, &commands, activeStageJSON(), lifecycleStatusJSON(ServiceStateRunning), "retry cleared")
	if _, err := i.StartServices(context.Background(), windowsLifecycleOptions()); err != nil {
		t.Fatal(err)
	}
	script := decodedPowerShellScriptContaining(t, commands, "Set-ScheduledTask")
	if !strings.Contains(script, "$task.Triggers = @()") {
		t.Fatal("pending retry retained")
	}
	if encodedScriptIndex(t, commands, "Start-ScheduledTask") >= 0 {
		t.Fatal("healthy bundle relaunched")
	}
}

func TestInstallAndAuthRefreshRejectLockContentionBeforeMutation(t *testing.T) {
	for _, name := range []string{"install", "refresh"} {
		t.Run(name, func(t *testing.T) {
			commands := []string{}
			i := lifecycleTestInstaller(t, &commands)
			i.LockServices = func(context.Context, sshClient, string, RemoteServiceInstaller) (RemoteServiceInstaller, func(), error) {
				return RemoteServiceInstaller{}, nil, errors.New("another service operation is in progress")
			}
			var err error
			if name == "install" {
				err = i.Install(context.Background(), InstallOptions{ServiceAuthToken: "token", ServiceTLS: testServiceTLSMaterial(), Package: ServicePackageRef{Platform: "windows"}})
			} else {
				err = i.RefreshServiceAuth(context.Background(), ServiceAuthOptions{Platform: "windows", ServiceAuthToken: "token", ServiceTLS: testServiceTLSMaterial()})
			}
			if err == nil || !strings.Contains(err.Error(), "another service operation") {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(commands) != 0 {
				t.Fatal("mutated before acquiring lock")
			}
		})
	}
}

func TestRestartDoesNotLaunchAfterStopConflict(t *testing.T) {
	commands := []string{}
	i := lifecycleTestInstaller(t, &commands, linuxActiveStageJSON(), linuxLifecycleStatus(ServiceStateConflict))
	status, err := i.RestartServices(context.Background(), linuxLifecycleOptions(linuxARM64ServicePlatform))
	if err == nil || status.State != ServiceStateConflict {
		t.Fatalf("state=%s err=%v", status.State, err)
	}
	for _, command := range commands {
		if strings.Contains(command, "NOCA_SERVICES_LAUNCH_STARTED") {
			t.Fatal("launched after stop failure")
		}
	}
}
