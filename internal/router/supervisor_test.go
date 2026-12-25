// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

// newTestSupervisor creates a Supervisor with a temp PID file path.
func newTestSupervisor(t *testing.T) (*Supervisor, string) {
	t.Helper()
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "router.pid")
	return &Supervisor{
		PIDPath:    pidPath,
		ListenAddr: ":19999",
	}, pidPath
}

func TestSupervisorStopWaitsForLifecycleLock(t *testing.T) {
	s, pidPath := newTestSupervisor(t)
	if err := os.WriteFile(pidPath, []byte("99999999"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock := flock.New(pidPath+".lock", flock.SetPermissions(0o600))
	if err := lock.Lock(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Unlock() }()
	done := make(chan error, 1)
	go func() { done <- s.Stop() }()
	select {
	case err := <-done:
		t.Fatalf("Stop bypassed lifecycle lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := os.Stat(pidPath); err != nil {
		t.Fatalf("PID file changed while lock held: %v", err)
	}
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not resume after lock release")
	}
}

func TestSupervisor_IsRunning_NoProxy(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.ListenAddr = ":19999"
	// Nothing is listening on :19999, so IsRunning should return false.
	if s.IsRunning() {
		t.Fatal("expected IsRunning to return false when nothing is listening")
	}
}

func TestSupervisor_IsRunning_WithHealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	s, pidPath := newTestSupervisor(t)
	// Write current process PID so readPID would work if called.
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}
	s.healthURL = srv.URL + "/health"

	if !s.IsRunning() {
		t.Fatal("expected IsRunning to return true with healthy httptest server")
	}
}

func TestSupervisor_Stop_RemovesPIDFile(t *testing.T) {
	s, pidPath := newTestSupervisor(t)

	// Write a fake PID that is virtually guaranteed not to exist.
	fakePID := 99999999
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(fakePID)), 0o644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}

	// Stop should not return an error even when the process doesn't exist,
	// and it must remove the PID file.
	if err := s.Stop(); err != nil {
		t.Fatalf("Stop returned unexpected error: %v", err)
	}

	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatal("expected PID file to be removed after Stop")
	}
}

func TestSupervisor_Status_Healthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":    "ok",
				"routes":    3,
				"providers": 2,
				"uptime":    "1h30m",
			})
			return
		}
		if r.URL.Path == "/metrics" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(TelemetrySnapshot{
				Recent:       []RecentRequest{{Alias: "noca/planning", Model: "m", LatMS: 12, Status: "ok"}},
				RouteMetrics: map[string][]MetricSample{"noca/planning": {{ReqS: 1}}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	s, pidPath := newTestSupervisor(t)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}
	s.healthURL = srv.URL + "/health"

	info, err := s.Status()
	if err != nil {
		t.Fatalf("Status returned error: %v", err)
	}
	if !info.Healthy {
		t.Error("expected Healthy=true")
	}
	if len(info.Recent) != 1 || info.Recent[0].Alias != "noca/planning" {
		t.Errorf("expected telemetry recent carried through, got %#v", info.Recent)
	}
	if len(info.RouteMetrics["noca/planning"]) != 1 {
		t.Errorf("expected route metrics carried through, got %#v", info.RouteMetrics)
	}
	if info.RouteCount != 3 {
		t.Errorf("expected RouteCount=3, got %d", info.RouteCount)
	}
	if info.Providers != 2 {
		t.Errorf("expected Providers=2, got %d", info.Providers)
	}
	if info.Uptime != "1h30m" {
		t.Errorf("expected Uptime='1h30m', got %q", info.Uptime)
	}
	if info.PID != os.Getpid() {
		t.Errorf("expected PID=%d, got %d", os.Getpid(), info.PID)
	}
}

func TestSupervisor_Status_NotRunning(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.ListenAddr = ":19999"
	// No PID file, no server — Status should return healthy=false with no error.
	info, err := s.Status()
	if err != nil {
		t.Fatalf("Status returned unexpected error: %v", err)
	}
	if info.Healthy {
		t.Error("expected Healthy=false when daemon is not running")
	}
}

func TestSupervisor_Status_UsesServingProcessPID(t *testing.T) {
	srv := httptest.NewServer(NewProxy(Config{}))
	defer srv.Close()
	s, pidPath := newTestSupervisor(t)
	if err := os.WriteFile(pidPath, []byte("99999999"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.healthURL = srv.URL + "/health"
	info, err := s.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !info.Healthy || info.PID != os.Getpid() {
		t.Fatalf("expected serving PID %d, got %#v", os.Getpid(), info)
	}
}

func TestSupervisor_ReadPID(t *testing.T) {
	s, pidPath := newTestSupervisor(t)
	if err := os.WriteFile(pidPath, []byte("12345"), 0o644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}
	pid, err := s.readPID()
	if err != nil {
		t.Fatalf("readPID returned error: %v", err)
	}
	if pid != 12345 {
		t.Errorf("expected PID 12345, got %d", pid)
	}
}

func TestSupervisor_ReadPID_Missing(t *testing.T) {
	s := &Supervisor{PIDPath: "/tmp/noca-supervisor-test-nonexistent-pid-file.pid"}
	_, err := s.readPID()
	if err == nil {
		t.Fatal("expected error for missing PID file, got nil")
	}
}

func TestEnsureRunningRejectsForeignHealthyListener(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","routes":1}`))
	}))
	defer server.Close()
	s, _ := newTestSupervisor(t)
	s.ListenAddr = strings.TrimPrefix(server.URL, "http://")
	s.healthURL = server.URL + "/health"
	if err := s.EnsureRunning(); err == nil || !strings.Contains(err.Error(), "unverified") {
		t.Fatalf("EnsureRunning() = %v, want ownership failure", err)
	}
	if !s.IsRunning() {
		t.Fatal("foreign listener was stopped")
	}
}

func TestEnsureRunningRejectsOccupiedPort(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	s, _ := newTestSupervisor(t)
	s.ListenAddr = strings.TrimPrefix(server.URL, "http://")
	s.healthURL = server.URL + "/health"
	if err := s.EnsureRunning(); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("EnsureRunning() = %v, want occupied-port failure", err)
	}
}
