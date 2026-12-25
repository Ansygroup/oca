// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type blockingLocalInstaller struct {
	entered chan struct{}
	proceed chan struct{}
}

func (b *blockingLocalInstaller) Install(ctx context.Context, _ InstallOptions) error {
	close(b.entered)
	select {
	case <-b.proceed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestConcurrentLocalRegistrationCannotProvisionTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms.yaml")
	installer := &blockingLocalInstaller{make(chan struct{}), make(chan struct{})}
	manager := &Manager{Store: NewFileStore(path), PlatformDetector: &fakePlatformDetector{platform: "linux-x86_64"}, ServicePackages: &fakeServicePackages{}, ServiceInstaller: installer}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := manager.Add(ctx, AddOptions{Kind: KindLocal, DisplayName: "first", Address: "127.0.0.1"})
		result <- err
	}()
	select {
	case <-installer.entered:
	case err := <-result:
		t.Fatalf("first registration failed: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Separate store and manager mimic a second CLI invocation. Missing service
	// dependencies also ensure it cannot get as far as provisioning.
	second := &Manager{Store: NewFileStore(path)}
	_, err := second.Add(ctx, AddOptions{Kind: KindLocal, DisplayName: "second", Address: "127.0.0.1"})
	if err == nil || !strings.Contains(err.Error(), "registration is in progress") {
		t.Fatalf("concurrent add: %v", err)
	}
	// Ordinary registry reads must not be blocked by a long installation.
	if _, err := second.Store.Load(); err != nil {
		t.Fatal(err)
	}
	close(installer.proceed)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	_, err = second.Add(ctx, AddOptions{Kind: KindLocal, DisplayName: "second", Address: "127.0.0.1"})
	if err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("subsequent add: %v", err)
	}
	records, err := second.Store.Load()
	if err != nil || len(records) != 1 || records[0].DisplayName != "first" {
		t.Fatalf("records=%+v error=%v", records, err)
	}
}

func TestLocalRegistrationReservationReleasedOnFailure(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	manager := &Manager{Store: store}
	_, err := manager.Add(context.Background(), AddOptions{Kind: KindLocal, DisplayName: "local", Address: "127.0.0.1"})
	if err == nil {
		t.Fatal("expected missing dependencies")
	}
	release, err := NewFileStore(store.path).reserveLocalAdd(context.Background())
	if err != nil {
		t.Fatalf("failed add retained reservation: %v", err)
	}
	release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.reserveLocalAdd(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reservation: %v", err)
	}
}

func TestLocalRegistrationReservationAcrossProcesses(t *testing.T) {
	if path := os.Getenv("NOCA_TEST_LOCAL_RESERVATION_PATH"); path != "" {
		checkLocalReservationChild(t, path)
		return
	}
	path := filepath.Join(t.TempDir(), "vms.yaml")
	release, err := NewFileStore(path).reserveLocalAdd(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(busy string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		child := exec.CommandContext(ctx, executable, "-test.run=^TestLocalRegistrationReservationAcrossProcesses$")
		child.Env = append(os.Environ(), "NOCA_TEST_LOCAL_RESERVATION_PATH="+path, "NOCA_TEST_LOCAL_RESERVATION_BUSY="+busy)
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("child reservation: %v\n%s", err, out)
		}
	}
	run("1")
	release()
	run("0")
}

func checkLocalReservationChild(t *testing.T, path string) {
	t.Helper()
	release, err := NewFileStore(path).reserveLocalAdd(context.Background())
	if os.Getenv("NOCA_TEST_LOCAL_RESERVATION_BUSY") == "1" {
		if err == nil {
			release()
			t.Fatal("child acquired parent's reservation")
		}
		if !strings.Contains(err.Error(), "registration is in progress") {
			t.Fatal(err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
}
