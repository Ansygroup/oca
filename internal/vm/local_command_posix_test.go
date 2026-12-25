// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLocalLockCancellationStopsChildrenAndReleasesLock(t *testing.T) {
	root := t.TempDir()
	script, platform := linuxServiceLockScript, "linux-x86_64"
	script = strings.ReplaceAll(script, "lock=/tmp/noca-service-lifecycle.lock", "lock="+shellQuote(filepath.Join(root, "lock")))
	if runtime.GOOS == "darwin" {
		platform = macOSARM64ServicePlatform
		script = strings.ReplaceAll(macOSServiceLockScript, `root="$HOME/.noca/services"`, "root="+shellQuote(root))
	}
	command := shellCommandPrefix + shellQuote(script)
	stream, err := openLocalServiceLockStream(command, platform)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := stream.awaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	started, mutation := filepath.Join(root, "started"), filepath.Join(root, "mutation")
	result := make(chan error, 1)
	go func() {
		_, err := stream.run(runCtx, localServiceClient{}, "touch "+shellQuote(started)+"; sleep 2; touch "+shellQuote(mutation))
		result <- err
	}()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("command exited before starting: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	stop()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("cancellation did not return")
	}
	next, err := openLocalServiceLockStream(command, platform)
	if err != nil {
		t.Fatal(err)
	}
	defer next.close()
	if err := next.awaitReady(ctx); err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	next.release()
	time.Sleep(2100 * time.Millisecond)
	if _, err := os.Stat(mutation); !os.IsNotExist(err) {
		t.Fatalf("child survived cancellation: %v", err)
	}
}

func TestLocalCommandCancellationKillsStubbornChildren(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runLocalServiceCommand(ctx, localServiceClient{}, "trap '' TERM; sleep 30")
	if err == nil || ctx.Err() == nil {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("cancellation waited for stubborn child")
	}
}
