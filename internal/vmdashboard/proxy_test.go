// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"ansy/oca/internal/vm"
)

func TestProxyRejectsMissingDesktopMetadataOnWebsocketHandshake(t *testing.T) {
	store := proxyTestStore(t, vm.Record{
		ID:          "vm-alpha",
		Kind:        vm.KindMultipass,
		DisplayName: "vm-alpha",
		CreatedAt:   time.Date(2026, 4, 14, 11, 0, 0, 0, time.UTC),
		UpdatedAt:   time.Date(2026, 4, 14, 11, 0, 0, 0, time.UTC),
	})

	ts := httptest.NewServer((&Proxy{}).Handler(store))
	defer ts.Close()

	ws, resp, err := websocket.DefaultDialer.Dial(websocketURL(ts.URL)+"/ws/vm?id=vm-alpha", nil)
	if err == nil {
		_ = ws.Close()
		t.Fatal("Dial() error = nil, want bad handshake")
	}
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		got := 0
		if resp != nil {
			got = resp.StatusCode
		}
		t.Fatalf("status = %d, want 400", got)
	}
}

func TestProxyDoesNotDialDesktopForNonWebsocketRequests(t *testing.T) {
	var dialCount atomic.Int32
	store := proxyTestStore(t, proxyReadyRecord())
	proxy := &Proxy{
		DialDesktop: func(context.Context, vm.Record) (net.Conn, error) {
			dialCount.Add(1)
			return nil, errors.New("should not dial")
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/ws/vm?id=vm-alpha", nil)
	rec := httptest.NewRecorder()
	proxy.Handler(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if got := dialCount.Load(); got != 0 {
		t.Fatalf("dial count = %d, want 0", got)
	}
}

func TestProxyReturnsBadGatewayWhenDesktopDialFailsAfterUpgradeRequest(t *testing.T) {
	store := proxyTestStore(t, proxyReadyRecord())
	proxy := &Proxy{
		DialDesktop: func(context.Context, vm.Record) (net.Conn, error) {
			return nil, errors.New("dial failed")
		},
	}

	ts := httptest.NewServer(proxy.Handler(store))
	defer ts.Close()

	ws, resp, err := websocket.DefaultDialer.Dial(websocketURL(ts.URL)+"/ws/vm?id=vm-alpha", nil)
	if err == nil {
		_ = ws.Close()
		t.Fatal("Dial() error = nil, want bad handshake")
	}
	if resp == nil || resp.StatusCode != http.StatusBadGateway {
		got := 0
		if resp != nil {
			got = resp.StatusCode
		}
		t.Fatalf("status = %d, want 502", got)
	}
}

func TestProxyForwardsWebsocketBinaryFramesToDesktopTCP(t *testing.T) {
	store := proxyTestStore(t, proxyReadyRecord())
	desktopConn, peerConn := net.Pipe()
	defer func() {
		_ = peerConn.Close()
	}()

	ts := httptest.NewServer((&Proxy{
		DialDesktop: func(context.Context, vm.Record) (net.Conn, error) {
			return desktopConn, nil
		},
	}).Handler(store))
	defer ts.Close()

	ws, _, err := websocket.DefaultDialer.Dial(websocketURL(ts.URL)+"/ws/vm?id=vm-alpha", nil)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer func() {
		_ = ws.Close()
	}()

	payload := []byte("hello desktop")
	if err := ws.WriteMessage(websocket.BinaryMessage, payload); err != nil {
		t.Fatalf("WriteMessage() error = %v", err)
	}

	if err := peerConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(peerConn, got); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("desktop payload = %q, want %q", got, payload)
	}
}

func TestProxyForwardsDesktopTCPBytesToWebsocket(t *testing.T) {
	store := proxyTestStore(t, proxyReadyRecord())
	desktopConn, peerConn := net.Pipe()
	defer func() {
		_ = peerConn.Close()
	}()

	ts := httptest.NewServer((&Proxy{
		DialDesktop: func(context.Context, vm.Record) (net.Conn, error) {
			return desktopConn, nil
		},
	}).Handler(store))
	defer ts.Close()

	ws, _, err := websocket.DefaultDialer.Dial(websocketURL(ts.URL)+"/ws/vm?id=vm-alpha", nil)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer func() {
		_ = ws.Close()
	}()

	payload := []byte("hello websocket")
	if _, err := peerConn.Write(payload); err != nil {
		t.Fatalf("desktop Write() error = %v", err)
	}

	if err := ws.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	messageType, got, err := ws.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage() error = %v", err)
	}
	if messageType != websocket.BinaryMessage {
		t.Fatalf("messageType = %d, want binary", messageType)
	}
	if string(got) != string(payload) {
		t.Fatalf("websocket payload = %q, want %q", got, payload)
	}
}

func TestServerCloseClosesActiveProxyTunnels(t *testing.T) {
	store := proxyTestStore(t, proxyReadyRecord())
	desktopConn, peerConn := net.Pipe()
	defer func() {
		_ = peerConn.Close()
	}()

	srv := New(store, func(context.Context, vm.Record) (net.Conn, error) {
		return desktopConn, nil
	})
	if err := srv.Start(""); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	client := &http.Client{Jar: jar}
	resp, err := client.Get(srv.URL())
	if err != nil {
		_ = srv.Close()
		t.Fatalf("bootstrap GET error = %v", err)
	}
	_ = resp.Body.Close()

	baseURL, err := url.Parse(srv.URL())
	if err != nil {
		_ = srv.Close()
		t.Fatalf("url.Parse() error = %v", err)
	}
	cookies := jar.Cookies(baseURL)
	header := http.Header{}
	header.Add("Cookie", cookieHeader(cookies))

	ws, _, err := websocket.DefaultDialer.Dial("ws://"+baseURL.Host+"/ws/vm?id=vm-alpha", header)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("Dial() error = %v", err)
	}
	defer func() {
		_ = ws.Close()
	}()

	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("ready")); err != nil {
		t.Fatalf("WriteMessage() error = %v", err)
	}
	buf := make([]byte, 5)
	if err := peerConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	if _, err := io.ReadFull(peerConn, buf); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	assertProxyTunnelClosed(t, ws, peerConn)
}

func assertProxyTunnelClosed(t *testing.T, ws *websocket.Conn, peerConn net.Conn) {
	t.Helper()
	if err := ws.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	_, _, err := ws.ReadMessage()
	if err == nil {
		t.Fatal("ReadMessage() error = nil, want closed tunnel")
	}
	if isTimeout(err) {
		t.Fatalf("ReadMessage() error = %v, want tunnel closure", err)
	}

	if err := peerConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	_, err = peerConn.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("desktop Read() error = nil, want closed tunnel")
	}
	if isTimeout(err) {
		t.Fatalf("desktop Read() error = %v, want closed tunnel", err)
	}
}

func proxyTestStore(t *testing.T, record vm.Record) *vm.Store {
	t.Helper()

	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	if err := store.Upsert(record); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	return store
}

func proxyReadyRecord() vm.Record {
	now := time.Date(2026, 4, 14, 11, 0, 0, 0, time.UTC)
	return vm.Record{
		ID:              "vm-alpha",
		Kind:            vm.KindMultipass,
		DisplayName:     "vm-alpha",
		DesktopType:     "vnc",
		DesktopHost:     "127.0.0.1",
		DesktopPort:     5901,
		DesktopPassword: "vnc-secret",
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func websocketURL(raw string) string {
	return "ws" + strings.TrimPrefix(raw, "http")
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
