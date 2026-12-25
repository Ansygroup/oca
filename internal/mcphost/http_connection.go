// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ansy/oca/internal/relay"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The SDK's raw connection deliberately does not run a ClientSession handshake.
// Observe the forwarded handshake so legacy servers also get a protocol header
// and their optional notification stream. Modern per-request metadata passes
// through the SDK without a second host-side MCP initialization.
type observedHTTPTransport struct {
	base     mcp.Transport
	client   *http.Client
	endpoint string
	protocol *atomic.Value
}
type connectionEvent struct {
	message jsonrpc.Message
	err     error
}
type observedHTTPConnection struct {
	mcp.Connection
	transport  *observedHTTPTransport
	ctx        context.Context
	cancel     context.CancelFunc
	events     chan connectionEvent
	once       sync.Once
	start      sync.Once
	mu         sync.Mutex
	initialize jsonrpc.ID
}

func (t *observedHTTPTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	c, err := t.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	child, cancel := context.WithCancel(ctx)
	connection := &observedHTTPConnection{Connection: c, transport: t, ctx: child, cancel: cancel, events: make(chan connectionEvent, 16)}
	go connection.receive()
	return connection, nil
}
func (c *observedHTTPConnection) emit(message jsonrpc.Message, err error) bool {
	select {
	case c.events <- connectionEvent{message: message, err: err}:
		return true
	case <-c.ctx.Done():
		return false
	}
}
func (c *observedHTTPConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	select {
	case event := <-c.events:
		return event.message, event.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, mcp.ErrConnectionClosed
	}
}
func (c *observedHTTPConnection) Close() error {
	var err error
	c.once.Do(func() { c.cancel(); err = c.Connection.Close() })
	return err
}
func (c *observedHTTPConnection) Write(ctx context.Context, message jsonrpc.Message) error {
	if request, ok := message.(*jsonrpc.Request); ok && request.Method == "initialize" {
		c.mu.Lock()
		c.initialize = request.ID
		c.mu.Unlock()
	}
	return c.Connection.Write(ctx, message)
}
func (c *observedHTTPConnection) receive() {
	for {
		message, err := c.Connection.Read(c.ctx)
		if err != nil {
			c.emit(nil, err)
			return
		}
		c.observe(message)
		if !c.emit(message, nil) {
			return
		}
	}
}
func (c *observedHTTPConnection) observe(message jsonrpc.Message) {
	response, ok := message.(*jsonrpc.Response)
	if !ok {
		return
	}
	c.mu.Lock()
	initialize := c.initialize
	c.mu.Unlock()
	if !initialize.IsValid() || response.ID != initialize {
		return
	}
	v, err := relay.Decode(response.Result)
	if err != nil {
		return
	}
	version := relay.Text(relay.Object(v)["protocolVersion"])
	if version == "" {
		return
	}
	c.start.Do(func() {
		c.transport.protocol.Store(version)
		if version < "2026-07-28" {
			go c.notifications(version)
		}
	})
}

// Reconnect only the optional GET stream. Never reconnect the underlying
// connection or replay POST requests: a tool may already have executed.
func (c *observedHTTPConnection) notifications(version string) {
	lastID := ""
	retry := time.Second
	for c.ctx.Err() == nil {
		err := c.notificationStream(version, &lastID, &retry)
		if c.ctx.Err() != nil || errors.Is(err, errNotificationsUnsupported) {
			return
		}
		var response *httpResponseError
		var protocol *relay.Error
		if errors.As(err, &response) {
			if response.status < 500 && response.status != 429 {
				c.emit(nil, safeConnectionError(err))
				return
			}
		} else if errors.As(err, &protocol) {
			c.emit(nil, err)
			return
		}
		// EOF and network failures are normal stream interruptions. A bounded
		// delay prevents a server that immediately closes GET from busy-looping.
		timer := time.NewTimer(retry)
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

var errNotificationsUnsupported = errors.New("notification stream unavailable")

func (c *observedHTTPConnection) notificationStream(version string, lastID *string, retry *time.Duration) error {
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, c.transport.endpoint, nil)
	if err != nil {
		return relay.Failure("connection_failed")
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("MCP-Protocol-Version", version)
	if id := c.SessionID(); id != "" {
		req.Header.Set("Mcp-Session-Id", id)
	}
	if *lastID != "" {
		req.Header.Set("Last-Event-ID", *lastID)
	}
	response, err := c.transport.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == 405 || response.StatusCode == 404 || response.StatusCode == 204 {
		return errNotificationsUnsupported
	}
	if response.StatusCode != 200 {
		return &httpResponseError{status: response.StatusCode, cause: httpFailure(response.StatusCode)}
	}
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		return errNotificationsUnsupported
	}
	return readNotificationEvents(response.Body, lastID, retry, func(b []byte) error {
		message, err := jsonrpc.DecodeMessage(b)
		if err != nil {
			return relay.Failure("connection_failed")
		}
		if !c.emit(message, nil) {
			return c.ctx.Err()
		}
		return nil
	})
}

func readNotificationEvents(input io.Reader, lastID *string, retry *time.Duration, emit func([]byte) error) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), relay.MaxFrame)
	event := notificationEvent{id: *lastID}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := event.dispatch(emit); err != nil {
				return err
			}
			*lastID = event.id
			event.data, event.kind = nil, ""
			continue
		}
		if err := event.field(line, retry); err != nil {
			return err
		}
	}
	// An incomplete final event is discarded; its ID must not be acknowledged.
	if errors.Is(scanner.Err(), bufio.ErrTooLong) {
		return relay.Failure("relay_frame_too_large")
	}
	return scanner.Err()
}

// A stream retains its ID across events, but resets event type and data.
type notificationEvent struct {
	data     []byte
	kind, id string
}

func (e *notificationEvent) dispatch(emit func([]byte) error) error {
	// Only default/message events carry JSON-RPC. Empty priming events
	// still advance the resume ID without attempting JSON decoding.
	if len(e.data) > 1 && (e.kind == "" || e.kind == "message") {
		return emit(e.data[:len(e.data)-1])
	}
	return nil
}

func (e *notificationEvent) field(line string, retry *time.Duration) error {
	field, value, _ := strings.Cut(line, ":")
	value = strings.TrimPrefix(value, " ")
	switch field {
	case "event":
		e.kind = value
	case "id":
		if !strings.ContainsRune(value, '\x00') {
			e.id = value
		}
	case "retry":
		updateNotificationRetry(value, retry)
	case "data":
		e.data = append(e.data, value...)
		e.data = append(e.data, '\n')
		if len(e.data) > relay.MaxFrame {
			return relay.Failure("relay_frame_too_large")
		}
	}
	return nil
}

func updateNotificationRetry(value string, retry *time.Duration) {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return
	}
	if ms, err := strconv.ParseUint(value, 10, 32); err == nil {
		*retry = min(30*time.Second, max(100*time.Millisecond, time.Duration(ms)*time.Millisecond))
	}
}

func httpFailure(status int) error {
	switch status {
	case 401:
		return relay.Failure("auth_required")
	case 403:
		return relay.Failure("access_denied")
	case 404:
		return relay.Failure("endpoint_not_found")
	default:
		return relay.Failure("http_error")
	}
}
