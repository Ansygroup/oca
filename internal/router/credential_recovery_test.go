// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"ansy/oca/internal/credentials"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type credentialRecoveryBackend struct {
	mu      sync.Mutex
	failure error
	key     string
	reads   int
}

func (b *credentialRecoveryBackend) read(ctx context.Context, _ string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reads++
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return []byte(b.key), b.failure
}
func (b *credentialRecoveryBackend) set(key string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.key, b.failure = key, err
}
func installRecoveryBackend(t *testing.T) *credentialRecoveryBackend {
	t.Helper()
	b := &credentialRecoveryBackend{failure: credentials.ErrLocked}
	previous := readProviderCredential
	readProviderCredential = b.read
	t.Cleanup(func() { readProviderCredential = previous })
	return b
}
func recoveryConfig(endpoint, ref string) Config {
	return Config{Providers: map[string]Provider{"test": {Type: "openai", BaseURL: endpoint, APIKeyRef: ref}}, Routes: map[string]Route{"model": {Provider: "test", Model: "model", Timeout: 10}}}
}

func TestCredentialRecoveryRestoresHealthAndInference(t *testing.T) {
	backend := installRecoveryBackend(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer recovered-key" {
			t.Error("credential not forwarded")
		}
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer upstream.Close()
	proxy := NewProxy(recoveryConfig(upstream.URL, "ref"))
	if getHealth(proxy).Code != http.StatusServiceUnavailable {
		t.Fatal("locked provider reported healthy")
	}
	backend.set("recovered-key", nil)
	if response := postJSON(proxy, "/v1/chat/completions", `{"model":"model","messages":[{"role":"user","content":"test"}]}`); response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	if getHealth(proxy).Code != http.StatusOK {
		t.Fatal("health did not recover")
	}
	backend.mu.Lock()
	reads := backend.reads
	backend.mu.Unlock()
	for range 3 {
		getHealth(proxy)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.reads != reads {
		t.Fatal("successful credential not cached")
	}
}

func TestCredentialRecoveryKeepsOldSnapshotUntilReloadReady(t *testing.T) {
	backend := installRecoveryBackend(t)
	backend.set("old-key", nil)
	proxy := NewProxy(recoveryConfig("http://old.invalid", "old"))
	backend.set("", credentials.ErrUnavailable)
	proxy.ReloadConfig(recoveryConfig("http://new.invalid", "new"))
	if proxy.config.Providers["test"].BaseURL != "http://old.invalid" {
		t.Fatal("failed reload replaced working configuration")
	}
	health := getHealth(proxy)
	if health.Code != http.StatusOK || decodeBody(t, health)["credential_reload_pending"] != true {
		t.Fatal("failed reload made a working snapshot unhealthy")
	}
	backend.set("new-key", nil)
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() { getHealth(proxy) })
	}
	group.Wait()
	waitForRecoveredCredential(t, proxy, "new-key")
	if getHealth(proxy).Code != http.StatusOK {
		t.Fatal("reload did not recover")
	}
	if provider := proxy.config.Providers["test"]; provider.BaseURL != "http://new.invalid" || provider.resolvedAPIKey != "new-key" {
		t.Fatal("recovered snapshot not published")
	}
	backend.set("rotated-key", nil)
	proxy.ReloadConfig(recoveryConfig("http://new.invalid", "new"))
	if proxy.config.Providers["test"].resolvedAPIKey != "rotated-key" {
		t.Fatal("explicit rotation not applied")
	}
}

func waitForRecoveredCredential(t *testing.T, proxy *Proxy, key string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		getHealth(proxy)
		proxy.mu.RLock()
		ready := proxy.config.Providers["test"].resolvedAPIKey == key && proxy.pendingCredentialError == nil
		proxy.mu.RUnlock()
		if ready {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("credential retry did not complete")
}

func TestFailedReloadDoesNotBlockHealthyRequests(t *testing.T) {
	backend := installRecoveryBackend(t)
	backend.set("old-key", nil)
	proxy := NewProxy(recoveryConfig("http://old.invalid", "old"))
	backend.set("", credentials.ErrLocked)
	proxy.ReloadConfig(recoveryConfig("http://new.invalid", "new"))
	started, release := make(chan struct{}), make(chan struct{})
	readProviderCredential = func(ctx context.Context, _ string) ([]byte, error) {
		close(started)
		select {
		case <-release:
			return []byte("new-key"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	t.Cleanup(func() {
		close(release)
		proxy.credentialMu.Lock()
		defer proxy.credentialMu.Unlock()
		if proxy.pendingCredentialError != nil {
			t.Error("released backend did not complete the pending reload")
		}
	})
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- getHealth(proxy) }()
	select {
	case health := <-response:
		if health.Code != http.StatusOK {
			t.Fatal("working router reported unhealthy")
		}
	case <-time.After(time.Second):
		t.Fatal("credential backend blocked active router health")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("pending credentials were not retried")
	}
}
