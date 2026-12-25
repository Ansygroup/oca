// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"sort"
	"sync"
	"time"
)

type RelayOptions struct {
	Registry, Target, Instance, SSHConfig, SSHHost, Socket string
	Servers                                                []string
	Output                                                 io.Writer
	Hooks                                                  Hooks
	Binding                                                string
}

// Relay runs until cancellation. Only the sandbox listener uses Python.
// The host owns upstream sessions, signed frames, scopes and approvals in Go.
func Relay(ctx context.Context, options RelayOptions) error {
	s, err := OpenLedger(ctx, options.Registry)
	if err != nil {
		return err
	}
	defer func() { _ = s.Db.Close() }()
	s.Hooks = options.Hooks
	epoch, err := s.RelayStart(ctx, options.Target, options.Instance, options.Servers, options.Binding)
	if err != nil {
		return err
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.RelayTouch(stop, options.Target, epoch, true)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	remote := []string{"/usr/local/bin/python3", "-I", "-m", "noca_agent.mcp_relay", "listen", "--socket", options.Socket}
	for _, name := range options.Servers {
		remote = append(remote, "--server", name)
	}
	command := exec.CommandContext(ctx, "ssh", "-F", options.SSHConfig, "-T", "-o", "BatchMode=yes", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ForkAfterAuthentication=no", "-o", "ConnectTimeout=15", options.SSHHost, QuoteCommand(remote))
	command.WaitDelay = 5 * time.Second
	in, err := command.StdinPipe()
	if err != nil {
		return err
	}
	out, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	diagnostic := &RelayDiagnostic{}
	command.Stderr = diagnostic
	if err = command.Start(); err != nil {
		return Failure("relay_unavailable")
	}
	go heartbeat(ctx, cancel, s, options.Target, epoch)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- Bridge(ctx, s, options.Registry, options.Servers, out, in, func() error {
			select {
			case <-ready:
				return Failure("relay_incompatible")
			default:
				close(ready)
			}
			if options.Output == nil {
				return nil
			}
			names := append([]string(nil), options.Servers...)
			sort.Strings(names)
			b, err := Canonical(value{"event": "mcp_relay_ready", "servers": names, "credentials": "host_local", "protocol": Version})
			if err != nil {
				return err
			}
			_, err = options.Output.Write(append(b, '\n'))
			return err
		})
	}()
	err = WaitBridge(ctx, ready, done)
	cancel()
	_ = in.Close()
	_ = out.Close()
	_ = command.Wait()
	// Closing the SSH pipes releases blocked reads/writes. Finish recording
	// interrupted dispatches before closing the host Ledger.
	<-done
	return diagnostic.Failure(err)
}

func heartbeat(ctx context.Context, cancel context.CancelFunc, s *Ledger, target, epoch string) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.RelayTouch(ctx, target, epoch, false); err != nil {
				cancel()
				return
			}
		}
	}
}
func WaitBridge(ctx context.Context, ready <-chan struct{}, done <-chan error) error {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err == nil {
			return Failure("relay_unavailable")
		}
		return err
	case <-timer.C:
		return Failure("relay_unavailable")
	case <-ready:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err == nil {
			return Failure("relay_unavailable")
		}
		return err
	}
}
func QuoteCommand(args []string) string {
	result := ""
	for _, s := range args {
		if result != "" {
			result += " "
		}
		result += "'" + ReplaceQuote(s) + "'"
	}
	return result
}

type FrameWriter struct {
	mu     sync.Mutex
	Writer io.Writer
}

func (w *FrameWriter) Send(v value) error {
	b, err := Canonical(v)
	if err != nil {
		return err
	}
	if len(b)+1 > MaxFrame {
		return Failure("relay_frame_too_large")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.Writer.Write(append(b, '\n'))
	return err
}

type SignedWriter struct {
	mu       sync.Mutex
	sequence int
	Output   *FrameWriter
	channel  string
	context  value
	Ledger   *Ledger
}

func (w *SignedWriter) Send(v value) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sequence++
	body := value{"version": Version, "scope": w.context["scope"], "generation": w.context["generation"], "channel": w.context["channel"], "sequence": w.sequence, "payload": v}
	proof, err := Sign(w.Ledger.Signer, body)
	if err != nil {
		return err
	}
	return w.Output.Send(value{"op": "message", "channel": w.channel, "message": value{"auth": proof}})
}

type RelaySession struct {
	Incoming chan value
	Cancel   context.CancelFunc
	Done     chan struct{}
	Output   *SignedWriter
	Proof    value
	closing  bool // Owned by the bridge's message-reading goroutine.
}

func Bridge(ctx context.Context, s *Ledger, registry string, names []string, input io.Reader, output io.Writer, ready func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sessions := map[string]*RelaySession{}
	defer CloseRelaySessions(sessions)
	w := &FrameWriter{Writer: output}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), MaxFrame)
	for scanner.Scan() {
		v, err := Decode(scanner.Bytes())
		frame := Object(v)
		if err != nil || frame == nil {
			return Failure("relay_access_denied")
		}
		if err := HandleRelayFrame(ctx, s, registry, names, sessions, w, frame, ready); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return Failure("relay_unavailable")
	}
	return nil
}

func CloseRelaySessions(sessions map[string]*RelaySession) {
	for _, session := range sessions {
		session.Cancel()
	}
	for _, session := range sessions {
		<-session.Done
	}
}

func HandleRelayFrame(ctx context.Context, s *Ledger, registry string, names []string, sessions map[string]*RelaySession, w *FrameWriter, frame value, ready func() error) error {
	switch frame["op"] {
	case "ready":
		if Number(frame["version"]) != Version {
			return Failure("relay_incompatible")
		}
		return ready()
	case "open":
		return OpenRelaySession(ctx, s, registry, names, sessions, w, frame)
	default:
		if session := sessions[Text(frame["channel"])]; session != nil {
			return DeliverRelayFrame(ctx, s, sessions, frame, session, w)
		}
		return nil
	}
}

func OpenRelaySession(ctx context.Context, s *Ledger, registry string, names []string, sessions map[string]*RelaySession, w *FrameWriter, frame value) error {
	reapClosedSessions(sessions)
	channel := Text(frame["channel"])
	proof := Object(frame["auth"])
	body := Object(proof["body"])
	if !HexID(Text(body["scope"]), 64) || !HexID(Text(body["generation"]), 32) || !HexID(Text(body["channel"]), 32) {
		return w.Send(value{"op": "close", "channel": channel})
	}
	signed := &SignedWriter{Output: w, channel: channel, context: body, Ledger: s}
	body, scope, err := s.Authenticate(ctx, proof, Object(frame["peer"]))
	if Object(frame["peer"]) == nil {
		err = Failure("relay_access_denied")
	}
	if err == nil {
		err = ValidateSessionOpen(body, names, sessions, channel)
	}
	if err != nil {
		_ = signed.Send(value{"op": "error", "code": ErrorCode(err)})
		return w.Send(value{"op": "close", "channel": channel})
	}
	name := Text(Object(body["payload"])["server"])
	if name != "" {
		if err = s.Hooks.Validate(registry, scope, name); err != nil {
			_ = signed.Send(value{"op": "error", "code": ErrorCode(err)})
			return w.Send(value{"op": "close", "channel": channel})
		}
	}
	if err = signed.Send(value{"op": "opened"}); err != nil {
		return err
	}
	child, cancel := context.WithCancel(ctx)
	session := &RelaySession{Incoming: make(chan value, 16), Cancel: cancel, Done: make(chan struct{}), Output: signed, Proof: body}
	sessions[channel] = session
	go func() {
		defer close(session.Done)
		if name == "" {
			controlSession(child, s, registry, scope, session)
		} else {
			s.Hooks.Session(child, s, registry, name, scope, session)
		}
	}()
	return nil
}
func ValidateSessionOpen(body value, names []string, sessions map[string]*RelaySession, channel string) error {
	payload := Object(body["payload"])
	if payload["op"] != "open" || sessions[channel] != nil || len(sessions) >= 32 {
		return Failure("relay_access_denied")
	}
	if payload["server"] == nil {
		return nil
	}
	name := Text(payload["server"])
	for _, n := range names {
		if n == name {
			return nil
		}
	}
	return Failure("relay_access_denied")
}

func DeliverRelayFrame(ctx context.Context, s *Ledger, sessions map[string]*RelaySession, frame value, session *RelaySession, w *FrameWriter) error {
	channel := Text(frame["channel"])
	if session.closing {
		return nil
	}
	if frame["op"] == "close" {
		session.Cancel()
		session.closing = true
		return nil
	}
	if frame["op"] != "message" {
		return nil
	}
	select {
	case <-session.Done:
		return nil
	default:
	}
	body, _, err := s.Authenticate(ctx, Object(frame["auth"]), nil)
	if err == nil {
		for _, k := range []string{"scope", "generation", "channel"} {
			if body[k] != session.Proof[k] {
				err = Failure("relay_access_denied")
				break
			}
		}
	}
	if err != nil {
		return session.Output.Send(value{"op": "error", "code": ErrorCode(err)})
	}
	select {
	case session.Incoming <- Object(body["payload"]):
		return nil
	default:
	}
	session.Cancel()
	session.closing = true
	_ = session.Output.Send(value{"op": "error", "code": "mcp_relay_busy"})
	return w.Send(value{"op": "close", "channel": channel})
}

// Keep closing sessions counted against the limit until cleanup finishes, and
// join them during bridge shutdown. Never block other channels on that cleanup.
func reapClosedSessions(sessions map[string]*RelaySession) {
	for channel, session := range sessions {
		if session.closing {
			select {
			case <-session.Done:
				delete(sessions, channel)
			default:
			}
		}
	}
}

func controlSession(ctx context.Context, s *Ledger, registry string, scope value, session *RelaySession) {
	for {
		select {
		case <-ctx.Done():
			return
		case payload := <-session.Incoming:
			result, err := ControlPayload(ctx, s, registry, scope, Text(session.Proof["scope"]), payload)
			if ctx.Err() != nil {
				return
			}
			response := value{"op": "control", "result": result}
			if err != nil {
				response = value{"op": "error", "code": ErrorCode(err)}
			}
			if session.Output.Send(response) != nil {
				return
			}
		}
	}
}
func ControlPayload(ctx context.Context, s *Ledger, registry string, scope value, id string, p value) (value, error) {
	if p["op"] != "control" {
		return nil, Failure("relay_method_denied")
	}
	if p["method"] == "ready" {
		return value{"ready": true}, nil
	}
	if s.Hooks.Control != nil && p["method"] != "prepare" && p["method"] != "complete" {
		return s.Hooks.Control(ctx, s, scope, id, p)
	}
	if p["method"] == "prepare" {
		for name := range Object(scope["servers"]) {
			if err := s.Hooks.Validate(registry, scope, name); err != nil {
				return nil, err
			}
		}
	}
	return s.Transaction(ctx, func(tx *LedgerTx) (value, error) {
		switch p["method"] {
		case "prepare":
			return s.Hooks.Prepare(tx, id, Text(p["request_id"]), Array(p["calls"]))
		case "complete":
			return Finish(tx, id, Text(Object(scope["identity"])["generation"]), Object(p["outcome"]))
		default:
			return nil, Failure("relay_method_denied")
		}
	})
}
