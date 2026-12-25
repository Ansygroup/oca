// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmdashboard

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"ansy/oca/internal/vm"
)

func TestServerRejectsUnauthenticatedDashboardRequests(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	for _, path := range []string{"/", "/api/vms", "/app.js"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s error = %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s status = %d, want 401", path, resp.StatusCode)
		}
	}

	ws, resp, err := websocket.DefaultDialer.Dial(websocketURL(ts.URL)+"/ws/vm?id=vm-alpha", nil)
	if err == nil {
		_ = ws.Close()
		t.Fatal("Dial() error = nil, want unauthorized handshake failure")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		got := 0
		if resp != nil {
			got = resp.StatusCode
		}
		t.Fatalf("websocket status = %d, want 401", got)
	}
}

func TestServerBootstrapTokenMintsSessionAndAllowsAuthenticatedFlow(t *testing.T) {
	fixture := newAuthenticatedDashboardFixture(t)
	assertDashboardBootstrap(t, fixture)
	assertDashboardVMList(t, fixture)
	assertDashboardAsset(t, fixture)
	assertDashboardDesktopPassword(t, fixture)
	assertDashboardWebSocket(t, fixture)
}

type authenticatedDashboardFixture struct {
	server *Server
	http   *httptest.Server
	client *http.Client
	jar    http.CookieJar
	peer   net.Conn
}

func newAuthenticatedDashboardFixture(t *testing.T) authenticatedDashboardFixture {
	t.Helper()
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 14, 11, 0, 0, 0, time.UTC)
	if err := store.Upsert(vm.Record{
		ID:              "vm-alpha",
		Kind:            vm.KindMultipass,
		DisplayName:     "vm-alpha",
		Address:         "192.168.64.8",
		Port:            22,
		Username:        "ubuntu",
		Password:        "ssh-secret",
		DesktopType:     "vnc",
		DesktopHost:     "192.168.64.8",
		DesktopPort:     5901,
		DesktopPassword: "vnc-secret",
		Status:          vm.StatusReady,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	desktopConn, peerConn := net.Pipe()
	t.Cleanup(func() {
		_ = peerConn.Close()
	})

	srv := New(store, func(context.Context, vm.Record) (net.Conn, error) {
		return desktopConn, nil
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	return authenticatedDashboardFixture{server: srv, http: ts, client: &http.Client{Jar: jar}, jar: jar, peer: peerConn}
}

func assertDashboardBootstrap(t *testing.T, fixture authenticatedDashboardFixture) {
	t.Helper()
	bootstrapURL := fixture.http.URL + "/?bootstrap=" + url.QueryEscape(fixture.server.bootstrapToken)
	resp, body := dashboardGET(t, fixture.client, bootstrapURL, "bootstrap GET")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "NOCA VM Dashboard") {
		t.Fatalf("bootstrap body missing dashboard shell:\n%s", body)
	}
}

func assertDashboardVMList(t *testing.T, fixture authenticatedDashboardFixture) {
	t.Helper()
	resp, body := dashboardGET(t, fixture.client, fixture.http.URL+"/api/vms", "authenticated GET /api/vms")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /api/vms status = %d, want 200", resp.StatusCode)
	}
	if strings.Contains(string(body), "desktopPassword") {
		t.Fatalf("/api/vms payload leaked desktopPassword:\n%s", body)
	}

	var payload []VMView
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(payload) != 1 || payload[0].ID != "vm-alpha" || payload[0].DesktopPort != 5901 {
		t.Fatalf("payload = %#v, want one dashboard-ready VM", payload)
	}
}

func assertDashboardAsset(t *testing.T, fixture authenticatedDashboardFixture) {
	t.Helper()
	resp, err := fixture.client.Get(fixture.http.URL + "/app.js")
	if err != nil {
		t.Fatalf("authenticated GET /app.js error = %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /app.js status = %d, want 200", resp.StatusCode)
	}
}

func assertDashboardDesktopPassword(t *testing.T, fixture authenticatedDashboardFixture) {
	t.Helper()
	resp, body := dashboardGET(t, fixture.client, fixture.http.URL+"/api/vm-desktop-password?id=vm-alpha", "authenticated GET desktop password")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET desktop password status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "vnc-secret") {
		t.Fatalf("desktop password response = %q, want password payload", body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func assertDashboardWebSocket(t *testing.T, fixture authenticatedDashboardFixture) {
	t.Helper()
	baseURL, err := url.Parse(fixture.http.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	cookies := fixture.jar.Cookies(baseURL)
	if len(cookies) == 0 {
		t.Fatal("bootstrap request did not mint a session cookie")
	}
	header := make(http.Header)
	header.Add("Cookie", cookieHeader(cookies))

	ws, _, err := websocket.DefaultDialer.Dial(websocketURL(fixture.http.URL)+"/ws/vm?id=vm-alpha", header)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	t.Cleanup(func() {
		_ = ws.Close()
	})

	payloadBytes := []byte("hello websocket")
	if err := ws.WriteMessage(websocket.BinaryMessage, payloadBytes); err != nil {
		t.Fatalf("WriteMessage() error = %v", err)
	}

	if err := fixture.peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	got := make([]byte, len(payloadBytes))
	if _, err := io.ReadFull(fixture.peer, got); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if string(got) != string(payloadBytes) {
		t.Fatalf("desktop payload = %q, want %q", got, payloadBytes)
	}
}

func dashboardGET(t *testing.T, client *http.Client, target, action string) (*http.Response, []byte) {
	t.Helper()
	resp, err := client.Get(target)
	if err != nil {
		t.Fatalf("%s error = %v", action, err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	return resp, body
}

func TestServerSessionCookieIsSecureOnHTTPS(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)
	ts := httptest.NewTLSServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Get(ts.URL + "/?bootstrap=" + url.QueryEscape(srv.bootstrapToken))
	if err != nil {
		t.Fatalf("bootstrap GET error = %v", err)
	}
	_ = resp.Body.Close()

	cookie := findCookie(resp.Cookies(), sessionCookieName)
	if cookie == nil {
		t.Fatal("bootstrap request did not mint a session cookie")
	}
	if !cookie.Secure {
		t.Fatalf("session cookie Secure = false, want true for HTTPS")
	}
	if !cookie.HttpOnly {
		t.Fatalf("session cookie HttpOnly = false, want true")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie SameSite = %v, want Lax", cookie.SameSite)
	}
}

func TestServerSessionCookieSupportsLocalHTTP(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/?bootstrap=" + url.QueryEscape(srv.bootstrapToken))
	if err != nil {
		t.Fatalf("bootstrap GET error = %v", err)
	}
	_ = resp.Body.Close()

	cookie := findCookie(resp.Cookies(), sessionCookieName)
	if cookie == nil {
		t.Fatal("bootstrap request did not mint a session cookie")
	}
	if cookie.Secure {
		t.Fatalf("session cookie Secure = true, want false for loopback HTTP")
	}
	if !cookie.HttpOnly {
		t.Fatalf("session cookie HttpOnly = false, want true")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie SameSite = %v, want Lax", cookie.SameSite)
	}
}

func TestServerServesDashboardShell(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/?bootstrap=" + url.QueryEscape(srv.bootstrapToken))
	if err != nil {
		t.Fatalf("GET root error = %v", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	for _, fragment := range []string{"NOCA VM Dashboard", "grid-selector", "dashboard-grid"} {
		if !strings.Contains(string(body), fragment) {
			t.Fatalf("body missing %q\n%s", fragment, body)
		}
	}
}

func TestServerServesDashboardStaticAssets(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	client := &http.Client{Jar: jar}
	resp, err := client.Get(ts.URL + "/?bootstrap=" + url.QueryEscape(srv.bootstrapToken))
	if err != nil {
		t.Fatalf("bootstrap GET error = %v", err)
	}
	_ = resp.Body.Close()

	for _, path := range []string{"/app.css", "/app.js", "/vendor/novnc/core/rfb.js"} {
		resp, err := client.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s error = %v", path, err)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			t.Fatalf("ReadAll() error = %v", readErr)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, resp.StatusCode)
		}
		if len(body) == 0 {
			t.Fatalf("GET %s returned empty body", path)
		}
	}
}

func TestDashboardCSSMakes1x1GridFillViewport(t *testing.T) {
	body, err := fs.ReadFile(assetFS, "app.css")
	if err != nil {
		t.Fatalf("ReadFile(app.css) error = %v", err)
	}

	css := string(body)
	for _, fragment := range []string{
		".app-shell {\n  min-height: 100vh;\n  display: grid;\n  grid-template-rows: auto minmax(0, 1fr) auto;",
		".grid {\n  display: grid;\n  gap: 16px;\n  padding: 16px 20px 24px;\n  min-height: 0;\n  height: 100%;",
		".grid-1x1 {\n  grid-template-columns: 1fr;\n  grid-template-rows: minmax(0, 1fr);\n  align-content: stretch;",
		".grid-2x2 {\n  grid-template-columns: repeat(2, minmax(0, 1fr));\n  grid-template-rows: repeat(2, minmax(0, 1fr));\n  align-content: stretch;",
		".grid-3x3 {\n  grid-template-columns: repeat(3, minmax(0, 1fr));\n  grid-template-rows: repeat(3, minmax(0, 1fr));\n  align-content: stretch;",
		".grid-1x1 .tile {\n  min-height: 0;\n  height: 100%;",
		".grid-2x2 .tile,\n.grid-3x3 .tile {\n  min-height: 0;\n  height: 100%;\n}",
		".grid-1x1 .tile-body {\n  min-height: 0;\n}",
		".grid-2x2 .tile-body,\n.grid-3x3 .tile-body {\n  min-height: 0;\n}",
	} {
		if !strings.Contains(css, fragment) {
			t.Fatalf("app.css missing %q\n%s", fragment, css)
		}
	}
}

func TestDashboardAssetsIncludePlaceholderTileSupport(t *testing.T) {
	jsBody, err := fs.ReadFile(assetFS, "app.js")
	if err != nil {
		t.Fatalf("ReadFile(app.js) error = %v", err)
	}
	js := string(jsBody)
	for _, fragment := range []string{
		"placeholderNames: new Map()",
		"function randomPlaceholderName(index)",
		"function placeholderVMs(visible)",
		"if (state.grid === \"1x1\" || visible.length === 0 || visible.length >= size)",
		"const key = `${state.grid}:${state.page}:${index}`;",
		"displayName: name,",
		"status: \"ready\"",
		"const tiles = visible.concat(placeholderVMs(visible));",
		"tile.className = vm.placeholder ? \"tile tile-placeholder\" : \"tile\";",
		"meta.textContent = String(vm.status || \"\").toUpperCase();",
		"statusNode.hidden = true;",
	} {
		if !strings.Contains(js, fragment) {
			t.Fatalf("app.js missing %q\n%s", fragment, js)
		}
	}
	for _, absent := range []string{
		"const id = document.createElement(\"span\")",
		"title.appendChild(id);",
		"statusNode.textContent = \"Waiting for a registered VM\";",
	} {
		if strings.Contains(js, absent) {
			t.Fatalf("app.js unexpectedly contains %q\n%s", absent, js)
		}
	}

	cssBody, err := fs.ReadFile(assetFS, "app.css")
	if err != nil {
		t.Fatalf("ReadFile(app.css) error = %v", err)
	}
	css := string(cssBody)
	for _, fragment := range []string{
		".tile-placeholder .tile-body {",
		"background: #2d2d2d;",
		".tile-placeholder .tile-screen {",
		"background: #2d2d2d;",
		".tile-meta {",
		"color: #6de58a;",
		"text-transform: uppercase;",
	} {
		if !strings.Contains(css, fragment) {
			t.Fatalf("app.css missing %q\n%s", fragment, css)
		}
	}
}

func TestServerStartExposesLocalURLAndServesDashboardRoot(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)

	if err := srv.Start(""); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	})

	url := srv.URL()
	if !strings.Contains(url, "bootstrap=") {
		t.Fatalf("URL() = %q, want bootstrap token in local URL", url)
	}
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("URL() = %q, want local http URL", url)
	}

	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET root error = %v", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET root status = %d, want 200", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if !strings.Contains(string(body), "NOCA VM Dashboard") {
		t.Fatalf("body = %q, want dashboard shell", body)
	}
}

func TestServerStartRejectsNonLocalBindAddress(t *testing.T) {
	store := vm.NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	srv := New(store, nil)

	err := srv.Start(":0")
	if err == nil {
		t.Fatal("Start() error = nil, want non-local bind rejection")
	}
	if !strings.Contains(err.Error(), "local-only") {
		t.Fatalf("Start() error = %q, want local-only validation error", err)
	}
	if got := srv.URL(); got != "" {
		t.Fatalf("URL() = %q, want empty URL after failed start", got)
	}
}

func cookieHeader(cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}
