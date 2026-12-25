// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConfigWatcher_DetectsChange(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "router.yaml")

	// Write initial YAML (empty config — no routes, no providers)
	initial := `listen: "127.0.0.1:8090"
routes: {}
providers: {}
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	var mu sync.Mutex
	var receivedCfg *Config
	var changeCount int

	watcher := &ConfigWatcher{
		Path: cfgPath,
		OnChange: func(cfg Config) {
			mu.Lock()
			defer mu.Unlock()
			c := cfg
			receivedCfg = &c
			changeCount++
		},
		OnError: func(err error) {
			t.Logf("watcher error: %v", err)
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := watcher.Start(ctx); err != nil {
			t.Logf("watcher exited: %v", err)
		}
	}()

	// Give the watcher time to start and register the file
	time.Sleep(200 * time.Millisecond)

	// Write updated YAML with one route and its provider
	updated := `listen: "127.0.0.1:8090"
providers:
  p1:
    type: openai
    api_key_env: OPENAI_API_KEY
routes:
  my-route:
    provider: p1
    model: gpt-4o
    timeout: 60
`
	if err := os.WriteFile(cfgPath, []byte(updated), 0o644); err != nil {
		t.Fatalf("write updated config: %v", err)
	}

	// Wait for debounce (100ms) + processing headroom
	time.Sleep(500 * time.Millisecond)

	cancel()

	mu.Lock()
	defer mu.Unlock()

	if receivedCfg == nil {
		t.Fatal("expected OnChange to be called, but it was not")
	}
	if got := len(receivedCfg.Routes); got != 1 {
		t.Errorf("expected 1 route in updated config, got %d", got)
	}
}

func TestConfigWatcher_InvalidConfigKeepsPrevious(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "router.yaml")

	// Write valid initial YAML
	initial := `listen: "127.0.0.1:8090"
routes: {}
providers: {}
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	var mu sync.Mutex
	var errCount int
	var changeCount int

	watcher := &ConfigWatcher{
		Path: cfgPath,
		OnChange: func(cfg Config) {
			mu.Lock()
			defer mu.Unlock()
			changeCount++
		},
		OnError: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			errCount++
			t.Logf("watcher error (expected): %v", err)
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := watcher.Start(ctx); err != nil {
			t.Logf("watcher exited: %v", err)
		}
	}()

	// Give the watcher time to start
	time.Sleep(200 * time.Millisecond)

	// Write invalid YAML
	if err := os.WriteFile(cfgPath, []byte("{{{invalid"), 0o644); err != nil {
		t.Fatalf("write invalid config: %v", err)
	}

	// Wait for debounce + processing
	time.Sleep(500 * time.Millisecond)

	cancel()

	mu.Lock()
	defer mu.Unlock()

	if errCount == 0 {
		t.Error("expected OnError to be called for invalid YAML, but it was not")
	}
	if changeCount != 0 {
		t.Errorf("expected OnChange NOT to be called for invalid YAML, but it was called %d time(s)", changeCount)
	}
}

func TestConfigWatcher_MissingFileDetectsCreation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "router.yaml")
	// File does NOT exist yet.

	var mu sync.Mutex
	var changeCount int

	watcher := &ConfigWatcher{
		Path: cfgPath,
		OnChange: func(cfg Config) {
			mu.Lock()
			defer mu.Unlock()
			changeCount++
		},
		OnError: func(err error) {
			t.Logf("watcher error: %v", err)
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start should NOT fail even though the file doesn't exist.
	errCh := make(chan error, 1)
	go func() {
		errCh <- watcher.Start(ctx)
	}()

	// Give watcher time to start.
	time.Sleep(200 * time.Millisecond)

	// Check Start didn't return an error.
	select {
	case err := <-errCh:
		t.Fatalf("Start returned early with error: %v", err)
	default:
		// Good — still running.
	}

	// Now create the file.
	content := "listen: \"127.0.0.1:8090\"\nroutes:\n  r:\n    provider: p\n    model: m\n    timeout: 60\nproviders:\n  p:\n    type: openai\n    api_key_env: K\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// Wait for debounce + processing.
	time.Sleep(500 * time.Millisecond)
	cancel()

	mu.Lock()
	defer mu.Unlock()
	if changeCount == 0 {
		t.Error("expected OnChange after file was created, but it was not called")
	}
}
