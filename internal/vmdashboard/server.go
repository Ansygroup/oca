// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"ansy/oca/internal/vm"
)

const (
	bootstrapQueryParam = "bootstrap"
	sessionCookieName   = "oca_vmdashboard_session"
	randomTokenSize     = 32
)

type Server struct {
	store          *vm.Store
	proxy          Proxy
	mux            *http.ServeMux
	http           *http.Server
	ln             net.Listener
	bootstrapToken string
	sessions       map[string]struct{}
	cursorSource   CursorSource
	err            error
	mu             sync.Mutex
}

func New(store *vm.Store, dial func(context.Context, vm.Record) (net.Conn, error)) *Server {
	s := &Server{
		store:          store,
		proxy:          Proxy{DialDesktop: dial},
		mux:            http.NewServeMux(),
		bootstrapToken: mustBootstrapToken(),
		sessions:       make(map[string]struct{}),
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.Handle("/", s.handleAssets())
	s.mux.HandleFunc("/api/vms", s.handleVMs)
	s.mux.HandleFunc("/api/vm-desktop-password", s.handleVMDesktopPassword)
	s.mux.HandleFunc("/api/vm-cursor-events", s.handleVMCursorEvents)
	s.mux.Handle("/ws/vm", s.proxy.Handler(s.store))
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

func (s *Server) Start(addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.ln != nil {
		return errors.New("vmdashboard server already started")
	}

	addr, err := localListenAddr(addr)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen dashboard server: %w", err)
	}

	srv := &http.Server{Handler: s.Handler()}
	s.http = srv
	s.ln = ln

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			s.err = errors.Join(s.err, err)
			s.mu.Unlock()
		}
	}()

	return nil
}

func (s *Server) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.ln == nil {
		return ""
	}
	return "http://" + s.ln.Addr().String() + "/?bootstrap=" + url.QueryEscape(s.bootstrapToken)
}

func (s *Server) Close() error {
	s.mu.Lock()
	httpSrv := s.http
	s.http = nil
	s.ln = nil
	s.sessions = make(map[string]struct{})
	serveErr := s.err
	s.err = nil
	s.mu.Unlock()

	proxyErr := s.proxy.Close()
	if httpSrv == nil {
		return errors.Join(proxyErr, serveErr)
	}

	err := httpSrv.Close()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(proxyErr, err, serveErr)
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeRequest(w, r) {
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) authorizeRequest(w http.ResponseWriter, r *http.Request) bool {
	if s.hasValidSession(r) {
		return true
	}

	if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if token := r.URL.Query().Get(bootstrapQueryParam); token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.bootstrapToken)) == 1 {
			if err := s.mintSessionCookie(w, r); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return false
			}
			return true
		}
	}

	http.Error(w, "dashboard authentication required", http.StatusUnauthorized)
	return false
}

func (s *Server) hasValidSession(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	_, ok := s.sessions[cookie.Value]
	return ok
}

func (s *Server) mintSessionCookie(w http.ResponseWriter, r *http.Request) error {
	sessionID, err := randomToken(randomTokenSize)
	if err != nil {
		return fmt.Errorf("mint dashboard session: %w", err)
	}

	s.mu.Lock()
	s.sessions[sessionID] = struct{}{}
	s.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func isSecureRequest(r *http.Request) bool {
	return r != nil && r.TLS != nil
}

func (s *Server) handleAssets() http.Handler {
	return http.FileServer(http.FS(assetFS))
}

func (s *Server) handleVMs(w http.ResponseWriter, _ *http.Request) {
	records, err := s.store.List()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	out := make([]VMView, 0, len(records))
	for _, record := range records {
		out = append(out, VMView{
			ID:                 record.ID,
			DisplayName:        record.DisplayName,
			Status:             string(record.Status),
			DesktopType:        record.DesktopType,
			DesktopHost:        record.DesktopHost,
			DesktopPort:        record.DesktopPort,
			HasDesktopPassword: s.hasDesktopPassword(record),
		})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) handleVMDesktopPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "vm id is required", http.StatusBadRequest)
		return
	}

	// Unknown VM is a 404. A registered VM whose credentials cannot be
	// resolved yet (migration pending, corrupt entry) is a conflict the
	// page can state honestly, and a registered VM with no desktop
	// password is an expected empty state, answered 200 with an empty
	// password so the page never logs a failed request for it.
	found, err := vmRegistered(s.store, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "vm not found", http.StatusNotFound)
		return
	}
	record, err := s.store.Get(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(DesktopCredentials{DesktopPassword: record.DesktopPassword})
}

// vmRegistered reports whether id is in the registry, without
// resolving credentials: a registered VM whose credentials still need
// migration exists, and must not be reported as not found.
func vmRegistered(store *vm.Store, id string) (bool, error) {
	records, err := store.List()
	if err != nil {
		return false, err
	}
	for _, record := range records {
		if record.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// hasDesktopPassword resolves credentials best-effort: any failure
// (migration pending, corrupt entry, no password stored) simply means
// the page cannot fetch a password for this desktop right now.
func (s *Server) hasDesktopPassword(record vm.Record) bool {
	if record.DesktopPassword != "" {
		return true
	}
	resolved, err := s.store.ResolveCredentials(record)
	return err == nil && resolved.DesktopPassword != ""
}

func localListenAddr(addr string) (string, error) {
	if addr == "" {
		return "127.0.0.1:0", nil
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("dashboard server requires a local-only listen address: %w", err)
	}

	switch host {
	case "127.0.0.1", "localhost", "::1":
		return net.JoinHostPort(host, port), nil
	default:
		return "", fmt.Errorf("dashboard server requires a local-only listen address, got %q", addr)
	}
}

func randomToken(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func mustBootstrapToken() string {
	token, err := randomToken(randomTokenSize)
	if err != nil {
		panic(fmt.Errorf("generate bootstrap token: %w", err))
	}
	return token
}
