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
	"os"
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
	if !strings.Contains(string(body), "Nothing here until you ask.") {
		t.Fatalf("bootstrap body missing dashboard shell:\n%s", body)
	}
}

func assertDashboardVMList(t *testing.T, fixture authenticatedDashboardFixture) {
	t.Helper()
	resp, body := dashboardGET(t, fixture.client, fixture.http.URL+"/api/vms", "authenticated GET /api/vms")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /api/vms status = %d, want 200", resp.StatusCode)
	}
	if strings.Contains(string(body), `"desktopPassword":`) || strings.Contains(string(body), "vnc-secret") {
		t.Fatalf("/api/vms payload leaked the desktop password:\n%s", body)
	}

	var payload []VMView
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(payload) != 1 || payload[0].ID != "vm-alpha" || payload[0].DesktopPort != 5901 || !payload[0].HasDesktopPassword {
		t.Fatalf("payload = %#v, want one dashboard-ready VM with a fetchable password", payload)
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
	for _, fragment := range []string{"Nothing here until you ask.", "Show everything", "agent-cursor"} {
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

func TestDashboardAssetsAppleUIAndAgentCursor(t *testing.T) {
	cssBody, err := fs.ReadFile(assetFS, "app.css")
	if err != nil {
		t.Fatalf("ReadFile(app.css) error = %v", err)
	}
	css := string(cssBody)
	for _, fragment := range []string{
		".hero{flex:1;",
		".screen{position:relative;min-height:420px;background:#000;overflow:hidden}",
		".agent-cursor{position:absolute;left:0;top:0;z-index:3;pointer-events:none;",
		".agent-cursor.clicking .agent-cursor-ring{animation:cursor-click .3s ease-out}",
		".chip{\n  min-height:44px;",
		"--faint:#6e6e73;",
		"@media (prefers-reduced-motion:reduce){",
		"*,*::before,*::after{animation:none!important;transition:none!important}",
	} {
		if !strings.Contains(css, fragment) {
			t.Fatalf("app.css missing %q\n%s", fragment, css)
		}
	}

	jsBody, err := fs.ReadFile(assetFS, "app.js")
	if err != nil {
		t.Fatalf("ReadFile(app.js) error = %v", err)
	}
	js := string(jsBody)
	for _, fragment := range []string{
		`globalThis.addEventListener("oca:agent-cursor"`,
		"globalThis.OCACursor = {",
		"function normalizeCursorPoint(detail)",
		"cursorState.timer = globalThis.setTimeout(hideAgentCursor, 4000);",
		"connection.viewOnly = true;",
		`c.setAttribute("aria-pressed", String(active));`,
		"function setLiveState(stateName, text)",
		"function renderClock()",
		// Honest state: unreachable needs the user, the hero and live
		// subtitles follow real counts/connection, and unavailable
		// desktops are decided before any request is made.
		`/\b(unreachable|degraded|offline|error|failed|failure|blocked|waiting|approval)\b/i`,
		`/\b(running|working|busy|active)\b/i`,
		`document.getElementById("hero-sub")`,
		`document.getElementById("live-sub")`,
		`"This desktop is unreachable."`,
		"if (!vm.hasDesktopPassword)",
	} {
		if !strings.Contains(js, fragment) {
			t.Fatalf("app.js missing %q\n%s", fragment, js)
		}
	}

	htmlBody, err := fs.ReadFile(assetFS, "index.html")
	if err != nil {
		t.Fatalf("ReadFile(index.html) error = %v", err)
	}
	html := string(htmlBody)
	if strings.Contains(html, "Tell OCA what to do") {
		t.Fatalf("index.html still carries the dead composer with no backend endpoint\n%s", html)
	}
	// Static claims the page cannot know before data/connection arrive.
	for _, claim := range []string{"Your desktops are working.", "Watching OCA work", "● live"} {
		if strings.Contains(html, claim) {
			t.Fatalf("index.html statically claims %q before any state is known\n%s", claim, html)
		}
	}
	for _, fragment := range []string{
		`id="agent-cursor"`,
		`class="agent-cursor-label">OCA</span>`,
		"Show everything",
		"Nothing here until you ask.",
		`aria-label="Show all desktops"`,
		`id="live-indicator"`,
		`aria-live="polite"`,
		`id="hero-sub"`,
		`id="live-sub"`,
		"Not connected · view only when live",
		`rel="icon" href="data:image/svg+xml,`,
	} {
		if !strings.Contains(html, fragment) {
			t.Fatalf("index.html missing %q\n%s", fragment, html)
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
	if !strings.Contains(string(body), "Nothing here until you ask.") {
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

// A registered VM whose credentials still need migration exists: the
// cursor stream must open (it carries no secret), the password
// endpoint must answer 409 with the reason, and the inventory must say
// no password is fetchable. None of these is a 404; only an unknown VM
// is. Regression: Show me logged a console 404 for such a VM.
func TestDashboardLegacyRecordIsNot404(t *testing.T) {
	dir := t.TempDir()
	registry := "vms:\n" +
		"  - id: vm-legacy\n" +
		"    kind: byovm\n" +
		"    display_name: \"Demo VM (synthetic)\"\n" +
		"    address: 127.0.0.1\n" +
		"    port: 22\n" +
		"    username: synthetic\n" +
		"    desktop_type: novnc\n" +
		"    desktop_host: 127.0.0.1\n" +
		"    desktop_port: 6080\n" +
		"    os: synthetic\n" +
		"    status: unreachable\n"
	if err := os.WriteFile(filepath.Join(dir, "vms.yaml"), []byte(registry), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	// NewStore (not NewFileStore) enables the credential store on
	// Linux, so resolving this legacy record requires migration.
	srv := New(vm.NewStore(filepath.Join(dir, "vms.yaml")), nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	client := &http.Client{Jar: jar}
	resp, _ := dashboardGET(t, client, ts.URL+"/?bootstrap="+url.QueryEscape(srv.bootstrapToken), "bootstrap GET")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap status = %d, want 200", resp.StatusCode)
	}

	resp, body := dashboardGET(t, client, ts.URL+"/api/vms", "GET /api/vms")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/vms status = %d, want 200", resp.StatusCode)
	}
	var payload []VMView
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(payload) != 1 || payload[0].Status != "unreachable" || payload[0].HasDesktopPassword {
		t.Fatalf("payload = %#v, want one unreachable VM with no fetchable password", payload)
	}

	resp, body = dashboardGET(t, client, ts.URL+"/api/vm-desktop-password?id=vm-legacy", "GET legacy password")
	if resp.StatusCode == http.StatusNotFound {
		t.Fatalf("legacy password status = 404, want a stated conflict, body %q", body)
	}
	if resp.StatusCode != http.StatusConflict && resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy password status = %d, want 409 (migration pending) or 200 empty, body %q", resp.StatusCode, body)
	}

	resp, body = dashboardGET(t, client, ts.URL+"/api/vm-desktop-password?id=vm-missing", "GET missing password")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing password status = %d, want 404, body %q", resp.StatusCode, body)
	}

	// Cursor stream: read the first event, then close. A 404 here is
	// the console error Show me used to log.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/vm-cursor-events?id=vm-legacy", nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	stream, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET cursor events error = %v", err)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("cursor events status = %d, want 200 stream for a registered VM", stream.StatusCode)
	}
	buf := make([]byte, 256)
	n, _ := stream.Body.Read(buf)
	if !strings.Contains(string(buf[:n]), `"state":"unavailable"`) {
		t.Fatalf("cursor stream first event = %q, want unavailable status", buf[:n])
	}
}
