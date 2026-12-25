// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ansy/oca/internal/systemcmd"
)

// Supervisor manages the lifecycle of the router daemon process.
type Supervisor struct {
	ConfigPath   string
	PIDPath      string
	ListenAddr   string
	LogPath      string
	healthURL    string // override for testing
	healthOnce   sync.Once
	healthClient *http.Client
}

// StatusInfo holds the current state of the router daemon.
type StatusInfo struct {
	Healthy       bool                      `json:"healthy"`
	PID           int                       `json:"pid"`
	ListenAddr    string                    `json:"listen"`
	RouteCount    int                       `json:"routes"`
	Providers     int                       `json:"providers"`
	Uptime        string                    `json:"uptime"`
	Metrics       []MetricSample            `json:"metrics"`
	Recent        []RecentRequest           `json:"recent"`
	RouteMetrics  map[string][]MetricSample `json:"route_metrics"`
	ProviderStats map[string]ProviderStat   `json:"provider_stats"`
}

// IsRunning returns true if the router daemon is reachable and healthy.
func (s *Supervisor) IsRunning() bool {
	resp, err := s.healthCheck()
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// IsOwnedRunning verifies the recorded process owns this router's listener.
func (s *Supervisor) IsOwnedRunning() bool {
	pid, err := s.readPID()
	if err != nil {
		return false
	}
	listener, err := s.findListenerPID()
	return err == nil && listener == pid && s.isNOCARouter()
}

// Stop signals only a process whose PID file, listener and health agree.
func (s *Supervisor) Stop() error {
	return s.withLifecycleLock(s.stop)
}

func (s *Supervisor) stop() error {
	pid, err := s.readPID()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pid: %w", err)
	}
	if !s.IsOwnedRunning() {
		proc, findErr := os.FindProcess(pid)
		if findErr == nil && proc.Signal(syscall.Signal(0)) == nil {
			return fmt.Errorf("refusing to stop unverified router process %d", pid)
		}
		return os.Remove(s.PIDPath)
	}
	if !s.killPID(pid) {
		return fmt.Errorf("could not stop router process %d", pid)
	}
	// The foreground process removes its own PID file on graceful exit.
	if err := os.Remove(s.PIDPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// killPID sends SIGTERM to a process and waits up to 5s for it to exit.
// Returns true if the process was found and signaled.
func (s *Supervisor) killPID(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return false
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			return true // process exited
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Force kill if still alive.
	_ = proc.Signal(syscall.SIGKILL)
	return true
}

// isNOCARouter checks if the process on our port is actually the NOCA
// router (not some other service). It hits /health and checks for the
// "routes" field which is unique to our router's health response.
func (s *Supervisor) isNOCARouter() bool {
	resp, err := s.healthCheck()
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false
	}
	// Our router returns "status", "routes", "providers", "uptime".
	// Check for "routes" — unlikely to be returned by a random service.
	_, hasRoutes := body["routes"]
	_, hasStatus := body["status"]
	return hasRoutes && hasStatus
}

// findListenerPID finds the PID of the process with a LISTEN socket on the
// router's port. Uses lsof with -sTCP:LISTEN to exclude clients that happen
// to have connections involving this port number.
func (s *Supervisor) findListenerPID() (int, error) {
	// Extract port from listen address.
	port := s.ListenAddr
	if idx := strings.LastIndex(port, ":"); idx >= 0 {
		port = port[idx+1:]
	}

	// -t: terse (PIDs only), -i :port: match port, -sTCP:LISTEN: LISTEN state only.
	lsofPath, err := systemcmd.LSOFPath()
	if err != nil {
		return 0, err
	}
	out, err := exec.Command(lsofPath, "-t", "-i", ":"+port, "-sTCP:LISTEN").Output()
	if err != nil {
		return 0, err
	}

	pidStr := strings.TrimSpace(string(out))
	if pidStr == "" {
		return 0, fmt.Errorf("no LISTEN process found on port %s", port)
	}

	// Multiple owners cannot establish one managed process identity.
	pids := strings.Fields(pidStr)
	first := pids[0]
	for _, pid := range pids[1:] {
		if pid != first {
			return 0, fmt.Errorf("multiple listeners on port %s", port)
		}
	}
	return strconv.Atoi(first)
}

// Status returns a StatusInfo describing the current state of the daemon.
func (s *Supervisor) Status() (StatusInfo, error) {
	pid, _ := s.readPID()

	info := StatusInfo{
		PID:        pid,
		ListenAddr: s.ListenAddr,
	}

	resp, err := s.healthCheck()
	if err != nil {
		return info, nil
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return info, nil
	}

	info.Healthy = true

	var body struct {
		PID       int    `json:"pid"`
		Routes    int    `json:"routes"`
		Providers int    `json:"providers"`
		Uptime    string `json:"uptime"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err == nil {
		// Foreground starts may have no PID file or one from an earlier daemon.
		if body.PID > 0 {
			info.PID = body.PID
		}
		info.RouteCount = body.Routes
		info.Providers = body.Providers
		info.Uptime = body.Uptime
	}

	if snap, err := s.fetchMetrics(); err == nil {
		info.Metrics = snap.Metrics
		info.Recent = snap.Recent
		info.RouteMetrics = snap.RouteMetrics
		info.ProviderStats = snap.ProviderStats
	}

	return info, nil
}

func (s *Supervisor) fetchMetrics() (TelemetrySnapshot, error) {
	var snap TelemetrySnapshot
	resp, err := s.metricsClient().Get(s.metricsURL())
	if err != nil {
		return snap, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return snap, fmt.Errorf("metrics status %d", resp.StatusCode)
	}
	err = json.NewDecoder(resp.Body).Decode(&snap)
	return snap, err
}

func (s *Supervisor) metricsURL() string {
	if s.healthURL != "" {
		return strings.TrimSuffix(s.healthURL, "/health") + "/metrics"
	}
	port := s.ListenAddr
	if idx := strings.LastIndex(port, ":"); idx >= 0 {
		port = port[idx+1:]
	}
	return "http://localhost:" + port + "/metrics"
}

func (s *Supervisor) metricsClient() *http.Client {
	s.healthOnce.Do(func() {
		s.healthClient = &http.Client{Timeout: 500 * time.Millisecond}
	})
	return s.healthClient
}

// EnsureRunning starts the daemon or reuses an owned healthy listener.
// A conflicting listener must never cause fallback to another port.
func (s *Supervisor) EnsureRunning() error {
	return s.withLifecycleLock(s.ensureRunning)
}

func (s *Supervisor) ensureRunning() error {
	if s.IsRunning() {
		pid, err := s.readPID()
		if err != nil {
			return fmt.Errorf("router port %s is occupied by an unverified process (missing valid PID file)", s.ListenAddr)
		}
		listener, err := s.findListenerPID()
		if err != nil || listener != pid || !s.isNOCARouter() {
			return fmt.Errorf("router port %s is occupied by an unverified process", s.ListenAddr)
		}
		return nil
	}
	// Check availability before creating a child. The child still binds the
	// same port and fails if another process wins the race after this check.
	ln, err := net.Listen("tcp", s.ListenAddr)
	if err != nil {
		return fmt.Errorf("router port %s is unavailable: %w", s.ListenAddr, err)
	}
	_ = ln.Close()

	// Clean stale PID file if present.
	if _, err := os.Stat(s.PIDPath); err == nil {
		_ = os.Remove(s.PIDPath)
	}

	if err := s.spawn(); err != nil {
		return fmt.Errorf("spawn router: %w", err)
	}

	// Poll health endpoint for up to 3 seconds.
	deadline := time.Now().Add(3 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		if s.IsOwnedRunning() {
			healthy = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !healthy {
		return fmt.Errorf("router did not become healthy within 3s")
	}

	return nil
}

// spawn starts the router daemon as a detached child process. Only the child
// publishes its PID, after successfully binding the listener. A losing child
// must never overwrite the PID of the process that owns the port.
func (s *Supervisor) spawn() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}

	args := []string{exe, "_router-serve", "--router-config", s.ConfigPath}

	// Redirect daemon stdout/stderr to a log file for diagnostics.
	var logFile *os.File
	if s.LogPath != "" {
		if err := os.MkdirAll(filepath.Dir(s.LogPath), 0o755); err != nil {
			return fmt.Errorf("create log directory: %w", err)
		}
		logFile, err = os.OpenFile(s.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fmt.Errorf("open router log: %w", err)
		}
	}

	attr := &os.ProcAttr{
		Files: []*os.File{nil, logFile, logFile},
		Env:   os.Environ(),
		Sys:   routerProcessAttributes(),
	}

	proc, err := os.StartProcess(exe, args, attr)
	if logFile != nil {
		_ = logFile.Close() // parent's copy; child inherits the FD
	}
	if err != nil {
		return fmt.Errorf("start process: %w", err)
	}

	// Release so the child is fully detached.
	if err := proc.Release(); err != nil {
		return fmt.Errorf("release process: %w", err)
	}

	return nil
}

// readPID reads and parses the PID file.
func (s *Supervisor) readPID() (int, error) {
	data, err := os.ReadFile(s.PIDPath)
	if err != nil {
		return 0, fmt.Errorf("read pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("parse pid: %w", err)
	}
	return pid, nil
}

// healthCheck performs a GET request to the health endpoint.
func (s *Supervisor) healthCheck() (*http.Response, error) {
	url := s.healthURL
	if url == "" {
		// Extract port from ListenAddr (handles both ":8090" and "0.0.0.0:8090").
		port := s.ListenAddr
		if idx := strings.LastIndex(port, ":"); idx >= 0 {
			port = port[idx+1:]
		}
		url = "http://localhost:" + port + "/health"
	}
	s.healthOnce.Do(func() {
		s.healthClient = &http.Client{Timeout: 500 * time.Millisecond}
	})
	return s.healthClient.Get(url)
}
