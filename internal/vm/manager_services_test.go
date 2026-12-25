// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestManagerServicesStatusUsesStoredConnectionAndPreservesCredentials(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	record := Record{
		ID: "vm-alpha", DisplayName: "windows-ax", Address: "10.0.0.30", Port: 2222,
		Username: "user", Password: "ssh-secret", ServiceAuthToken: "service-token",
		ServicePlatform: "windows",
	}
	if err := store.Upsert(record); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	controller := &fakeServiceLifecycleController{observeStatus: ServiceLifecycleStatus{State: ServiceStateRunning}}
	manager := &Manager{Store: store, ServiceController: controller}

	status, err := manager.ServicesStatus(context.Background(), "windows-ax")
	if err != nil {
		t.Fatalf("ServicesStatus() error = %v", err)
	}
	if status.VM != "windows-ax" || controller.lastOptions.Platform != "windows" {
		t.Fatalf("status = %#v, options = %#v", status, controller.lastOptions)
	}
	if got := controller.lastOptions.Connection; got.Host != record.Address || got.Port != record.Port || got.Username != record.Username || got.Password != record.Password {
		t.Fatalf("connection = %#v", got)
	}
	after, err := store.Get("vm-alpha")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if after.ServiceAuthToken != "service-token" || after.Password != "ssh-secret" {
		t.Fatalf("credentials changed after status: %#v", after)
	}
}

func TestManagerServicesRestartUsesAtomicControllerAndPreservesToken(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := store.Upsert(Record{
		ID: "windows-ax", DisplayName: "windows-ax", Address: "10.0.0.30", Port: 22,
		Username: "user", Password: "ssh-secret", ServiceAuthToken: "service-token", ServicePlatform: "windows",
	}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	controller := &fakeServiceLifecycleController{
		stopStatus:  ServiceLifecycleStatus{State: ServiceStateStopped},
		startStatus: ServiceLifecycleStatus{State: ServiceStateRunning},
	}
	manager := &Manager{Store: store, ServiceController: controller}

	status, err := manager.ServicesRestart(context.Background(), "windows-ax")
	if err != nil {
		t.Fatalf("ServicesRestart() error = %v", err)
	}
	if status.State != ServiceStateRunning || !reflect.DeepEqual(controller.calls, []string{"restart"}) {
		t.Fatalf("status = %#v, calls = %#v", status, controller.calls)
	}
	after, _ := store.Get("windows-ax")
	if after.ServiceAuthToken != "service-token" {
		t.Fatalf("service token changed to %q", after.ServiceAuthToken)
	}
}

func TestManagerServicesRestartDoesNotStartAfterStopFailure(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := store.Upsert(Record{ID: "vm-alpha", Address: "10.0.0.30", Username: "user", Password: "secret", ServicePlatform: "windows"}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	controller := &fakeServiceLifecycleController{
		stopStatus: ServiceLifecycleStatus{State: ServiceStateConflict},
		stopErr:    errors.New("stop failed"),
	}
	manager := &Manager{Store: store, ServiceController: controller}

	status, err := manager.ServicesRestart(context.Background(), "vm-alpha")
	if err == nil || !strings.Contains(err.Error(), "stop failed") {
		t.Fatalf("ServicesRestart() error = %v", err)
	}
	if !reflect.DeepEqual(controller.calls, []string{"restart"}) {
		t.Fatalf("calls = %#v", controller.calls)
	}
	if status.State != ServiceStateConflict {
		t.Fatalf("status = %#v, want stop failure status", status)
	}
	if status.Error != "stop failed" {
		t.Fatalf("status error = %q, want stop failure", status.Error)
	}
}

func TestManagerServicesRequiresRecordedPlatform(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := store.Upsert(Record{ID: "vm-alpha", Address: "10.0.0.30", Username: "user", Password: "secret"}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	manager := &Manager{Store: store, ServiceController: &fakeServiceLifecycleController{}}
	status, err := manager.ServicesStatus(context.Background(), "vm-alpha")
	if err == nil || !strings.Contains(err.Error(), "does not record") || status.State != ServiceStateError || status.Error == "" || status.VM != "vm-alpha" {
		t.Fatalf("status = %#v, error = %v", status, err)
	}
}

func TestManagerServicesNormalizesControllerFailureWithoutStatus(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := store.Upsert(Record{ID: "vm-alpha", DisplayName: "alpha", Address: "10.0.0.30", Username: "user", Password: "secret", ServicePlatform: "linux-arm64"}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	manager := &Manager{Store: store, ServiceController: &fakeServiceLifecycleController{observeErr: errors.New("controller failed")}}
	status, err := manager.ServicesStatus(context.Background(), "vm-alpha")
	if err == nil || status.State != ServiceStateError || status.Error != "controller failed" || status.VM != "alpha" {
		t.Fatalf("status = %#v, error = %v", status, err)
	}
}

type fakeServiceLifecycleController struct {
	observeStatus ServiceLifecycleStatus
	startStatus   ServiceLifecycleStatus
	stopStatus    ServiceLifecycleStatus
	observeErr    error
	startErr      error
	stopErr       error
	lastOptions   ServiceLifecycleOptions
	calls         []string
}

func (f *fakeServiceLifecycleController) ObserveServices(_ context.Context, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
	f.calls = append(f.calls, "observe")
	f.lastOptions = opts
	return f.observeStatus, f.observeErr
}

func (f *fakeServiceLifecycleController) StartServices(_ context.Context, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
	f.calls = append(f.calls, "start")
	f.lastOptions = opts
	return f.startStatus, f.startErr
}

func (f *fakeServiceLifecycleController) StopServices(_ context.Context, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
	f.calls = append(f.calls, "stop")
	f.lastOptions = opts
	return f.stopStatus, f.stopErr
}

func (f *fakeServiceLifecycleController) RestartServices(_ context.Context, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
	f.calls = append(f.calls, "restart")
	f.lastOptions = opts
	if f.stopErr != nil {
		return f.stopStatus, f.stopErr
	}
	return f.startStatus, f.startErr
}
