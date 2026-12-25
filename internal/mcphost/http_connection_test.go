// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

func TestNotificationEvents(t *testing.T) {
	id, retry := "old", time.Second
	var got []string
	input := ": heartbeat\r\nevent: keepalive\r\ndata: not json\r\nid: keepalive\r\n\r\n" +
		"event: message\ndata: {\ndata: }\nid: next\nretry: 150\n\n" +
		"data: default\n\nid:\n\nid: unfinished\ndata: dropped"
	err := readNotificationEvents(strings.NewReader(input), &id, &retry, func(b []byte) error { got = append(got, string(b)); return nil })
	if err != nil || len(got) != 2 || got[0] != "{\n}" || got[1] != "default" || id != "" || retry != 150*time.Millisecond {
		t.Fatalf("got=%q id=%q retry=%v err=%v", got, id, retry, err)
	}
}

func TestNotificationEmptyPrimingEvents(t *testing.T) {
	for _, event := range []string{"", "event: message\n"} {
		t.Run(event, func(t *testing.T) {
			id, retry := "", time.Second
			calls := 0
			emit := func(data []byte) error {
				calls++
				_, err := jsonrpc.DecodeMessage(data)
				return err
			}
			input := "id: resume-token\n" + event + "retry: 150\ndata:\n\n"
			if err := readNotificationEvents(strings.NewReader(input), &id, &retry, emit); err != nil {
				t.Fatal(err)
			}
			if calls != 0 || id != "resume-token" || retry != 150*time.Millisecond {
				t.Fatalf("calls=%d id=%q retry=%v", calls, id, retry)
			}
			// A subsequent real notification must still reach the decoder.
			input = "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n"
			if err := readNotificationEvents(strings.NewReader(input), &id, &retry, emit); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || id != "resume-token" {
				t.Fatalf("calls=%d id=%q", calls, id)
			}
		})
	}
}

type notificationBase struct{ writes atomic.Int32 }

func (*notificationBase) Read(ctx context.Context) (jsonrpc.Message, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (c *notificationBase) Write(context.Context, jsonrpc.Message) error { c.writes.Add(1); return nil }
func (*notificationBase) Close() error                                   { return nil }
func (*notificationBase) SessionID() string                              { return "original-session" }

func TestNotificationReconnectPreservesSessionAndDoesNotReplay(t *testing.T) {
	var gets atomic.Int32
	headers := make(chan http.Header, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		n := gets.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = io.WriteString(w, "event: keepalive\ndata: alive\n\nid: checkpoint\nretry: 100\ndata:\n\n")
			return
		}
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\nid: next\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	base := &notificationBase{}
	c := &observedHTTPConnection{Connection: base, transport: &observedHTTPTransport{endpoint: server.URL, client: server.Client()}, ctx: ctx, cancel: cancel, events: make(chan connectionEvent, 16)}
	defer func() { _ = c.Close() }()
	done := make(chan struct{})
	go func() { defer close(done); c.notifications("2025-11-25") }()
	request := &jsonrpc.Request{Method: "tools/call"}
	if err := c.Write(ctx, request); err != nil {
		t.Fatal(err)
	}
	message, err := c.Read(ctx)
	if err != nil || message.(*jsonrpc.Request).Method != "notifications/tools/list_changed" {
		t.Fatalf("message=%v err=%v", message, err)
	}
	first, second := <-headers, <-headers
	if first.Get("Last-Event-ID") != "" || second.Get("Last-Event-ID") != "checkpoint" || second.Get("Mcp-Session-Id") != "original-session" || second.Get("MCP-Protocol-Version") != "2025-11-25" || base.writes.Load() != 1 {
		t.Fatalf("headers=%v writes=%d", second, base.writes.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("notification reconnect did not stop")
	}
}

func TestNotificationsUnsupportedAndAuthenticationFailure(t *testing.T) {
	for _, status := range []int{204, 404, 405, 401, 403} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := &observedHTTPConnection{Connection: &notificationBase{}, transport: &observedHTTPTransport{endpoint: server.URL, client: server.Client()}, ctx: ctx, cancel: cancel, events: make(chan connectionEvent, 1)}
			c.notifications("2025-11-25")
			select {
			case e := <-c.events:
				if status != 401 && status != 403 {
					t.Fatalf("optional GET failed session: %v", e.err)
				}
			default:
				if status == 401 || status == 403 {
					t.Fatal("authentication error hidden")
				}
			}
		})
	}
}
