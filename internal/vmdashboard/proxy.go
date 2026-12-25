// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"

	"github.com/gorilla/websocket"

	"ansy/oca/internal/vm"
)

type Proxy struct {
	DialDesktop func(context.Context, vm.Record) (net.Conn, error)
	mu          sync.Mutex
	tunnels     map[*proxyTunnel]struct{}
}

type proxyTunnel struct {
	ws      *websocket.Conn
	desktop net.Conn
}

func (p *Proxy) Handler(store *vm.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.handleRequest(store, w, r)
	})
}

func (p *Proxy) handleRequest(store *vm.Store, w http.ResponseWriter, r *http.Request) {
	record, ok := proxyRecordForRequest(store, w, r)
	if !ok {
		return
	}
	desktopConn, err := p.dialDesktop(r.Context(), record)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	p.serveTunnel(w, r, desktopConn)
}

func proxyRecordForRequest(store *vm.Store, w http.ResponseWriter, r *http.Request) (vm.Record, bool) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "invalid vm id", http.StatusBadRequest)
		return vm.Record{}, false
	}
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return vm.Record{}, false
	}
	found, err := vmRegistered(store, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return vm.Record{}, false
	}
	if !found {
		http.Error(w, "vm not found", http.StatusNotFound)
		return vm.Record{}, false
	}
	record, err := store.Get(id)
	if err != nil {
		// Registered but credentials unresolved (migration pending):
		// a conflict, not a missing VM.
		http.Error(w, err.Error(), http.StatusConflict)
		return vm.Record{}, false
	}
	if record.DesktopType == "" || record.DesktopHost == "" || record.DesktopPort <= 0 {
		http.Error(w, "vm desktop metadata is incomplete", http.StatusBadRequest)
		return vm.Record{}, false
	}
	return record, true
}

func (p *Proxy) serveTunnel(w http.ResponseWriter, r *http.Request, desktopConn net.Conn) {
	upgrader := websocket.Upgrader{}
	wsConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		_ = desktopConn.Close()
		return
	}
	defer func() { _ = wsConn.Close() }()
	defer func() { _ = desktopConn.Close() }()

	tunnel := &proxyTunnel{ws: wsConn, desktop: desktopConn}
	p.registerTunnel(tunnel)
	defer p.unregisterTunnel(tunnel)

	errCh := make(chan error, 2)
	report := firstErrorReporter(errCh)
	go proxyWebsocketToDesktop(wsConn, desktopConn, report)
	go proxyDesktopToWebsocket(desktopConn, wsConn, report)
	<-errCh
}

func firstErrorReporter(errCh chan<- error) func(error) {
	var once sync.Once
	return func(err error) {
		once.Do(func() { errCh <- err })
	}
}

func proxyWebsocketToDesktop(wsConn *websocket.Conn, desktopConn net.Conn, report func(error)) {
	for {
		messageType, payload, err := wsConn.ReadMessage()
		if err != nil {
			report(err)
			return
		}
		if messageType != websocket.BinaryMessage {
			continue
		}
		if _, err := desktopConn.Write(payload); err != nil {
			report(err)
			return
		}
	}
}

func proxyDesktopToWebsocket(desktopConn net.Conn, wsConn *websocket.Conn, report func(error)) {
	buf := make([]byte, 32*1024)
	for {
		n, err := desktopConn.Read(buf)
		if n > 0 {
			if writeErr := wsConn.WriteMessage(websocket.BinaryMessage, buf[:n]); writeErr != nil {
				report(writeErr)
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				report(nil)
				return
			}
			report(err)
			return
		}
	}
}

func (p *Proxy) Close() error {
	p.mu.Lock()
	tunnels := make([]*proxyTunnel, 0, len(p.tunnels))
	for tunnel := range p.tunnels {
		tunnels = append(tunnels, tunnel)
	}
	p.mu.Unlock()

	var err error
	for _, tunnel := range tunnels {
		err = errors.Join(err, tunnel.ws.Close(), tunnel.desktop.Close())
	}
	return err
}

func (p *Proxy) registerTunnel(tunnel *proxyTunnel) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.tunnels == nil {
		p.tunnels = make(map[*proxyTunnel]struct{})
	}
	p.tunnels[tunnel] = struct{}{}
}

func (p *Proxy) unregisterTunnel(tunnel *proxyTunnel) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.tunnels, tunnel)
}

func (p *Proxy) dialDesktop(ctx context.Context, record vm.Record) (net.Conn, error) {
	if p.DialDesktop != nil {
		return p.DialDesktop(ctx, record)
	}

	var d net.Dialer
	return d.DialContext(ctx, "tcp", net.JoinHostPort(record.DesktopHost, strconv.Itoa(record.DesktopPort)))
}
