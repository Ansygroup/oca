// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestTargetAddress(t *testing.T) {
	if got := targetAddress("10.0.0.10", 2222); got != "10.0.0.10:2222" {
		t.Fatalf("targetAddress() = %q", got)
	}
}

func TestSSHValidatorValidateUsesPasswordAuthAndSessionOnly(t *testing.T) {
	var gotNetwork string
	var gotAddr string
	var gotConfig *ssh.ClientConfig
	runCalled := false

	validator := SSHValidator{
		Timeout: 5 * time.Second,
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			gotNetwork = network
			gotAddr = addr
			gotConfig = config
			return &fakeSSHClient{
				session: &fakeSSHSession{
					runFn: func(cmd string) error {
						runCalled = true
						return nil
					},
				},
			}, nil
		},
	}

	if err := validator.Validate(context.Background(), "10.0.0.10", 2222, "ubuntu", "secret"); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	if gotNetwork != "tcp" {
		t.Fatalf("network = %q, want tcp", gotNetwork)
	}
	if gotAddr != "10.0.0.10:2222" {
		t.Fatalf("addr = %q, want %q", gotAddr, "10.0.0.10:2222")
	}
	if gotConfig == nil {
		t.Fatal("gotConfig = nil")
	}
	if gotConfig.User != "ubuntu" {
		t.Fatalf("config.User = %q, want ubuntu", gotConfig.User)
	}
	if len(gotConfig.Auth) != 2 {
		t.Fatalf("len(config.Auth) = %d, want 2", len(gotConfig.Auth))
	}
	if gotConfig.HostKeyCallback == nil {
		t.Fatal("config.HostKeyCallback = nil")
	}
	if runCalled {
		t.Fatal("session.Run() was called, want pure SSH/session validation without remote command execution")
	}
}

func TestSSHValidatorValidateWrapsDialError(t *testing.T) {
	validator := SSHValidator{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			return nil, errors.New("dial failed")
		},
	}

	err := validator.Validate(context.Background(), "10.0.0.10", 22, "ubuntu", "secret")
	if err == nil {
		t.Fatal("Validate() error = nil, want dial failure")
	}
	if !strings.Contains(err.Error(), "ssh validate 10.0.0.10:22") {
		t.Fatalf("Validate() error = %v, want wrapped target address", err)
	}
}

func TestSSHValidatorValidateClosesSessionAfterSuccessfulValidation(t *testing.T) {
	sessionClosed := make(chan struct{})

	validator := SSHValidator{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{
				session: &fakeSSHSession{
					sessionClosed: sessionClosed,
				},
			}, nil
		},
	}

	if err := validator.Validate(context.Background(), "10.0.0.10", 22, "ubuntu", "secret"); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	select {
	case <-sessionClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("session was not closed after validation")
	}
}

func TestSSHValidatorValidateHonorsContextCancellationDuringHandshake(t *testing.T) {
	validator := SSHValidator{
		Timeout: 5 * time.Second,
		DialConn: func(ctx context.Context, network, addr string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer func() {
					_ = server.Close()
				}()
				<-ctx.Done()
			}()
			return client, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- validator.Validate(ctx, "127.0.0.1", 2222, "ubuntu", "secret")
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Validate() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Validate() did not return after handshake cancellation")
	}
}

func TestSSHValidatorValidateHonorsContextCancellationDuringSessionAcquisition(t *testing.T) {
	started := make(chan struct{})
	clientClosed := make(chan struct{})

	validator := SSHValidator{
		Dial: func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{
				newSessionStarted: started,
				newSessionBlock:   true,
				closed:            clientClosed,
				session:           &fakeSSHSession{},
			}, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- validator.Validate(ctx, "10.0.0.10", 22, "ubuntu", "secret")
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("NewSession() did not start")
	}

	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Validate() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Validate() did not return after session acquisition cancellation")
	}

	select {
	case <-clientClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("client was not closed after cancellation")
	}
}

type fakeSSHClient struct {
	session           sshSession
	err               error
	newSessionStarted chan struct{}
	newSessionBlock   bool
	closed            chan struct{}
	once              sync.Once
}

func (c *fakeSSHClient) NewSession() (sshSession, error) {
	if c.newSessionStarted != nil {
		close(c.newSessionStarted)
		c.newSessionStarted = nil
	}
	if c.err != nil {
		return nil, c.err
	}
	if c.newSessionBlock {
		select {
		case <-c.closed:
		case <-time.After(2 * time.Second):
			return nil, context.DeadlineExceeded
		}
	}
	return c.session, nil
}

func (c *fakeSSHClient) Close() error {
	c.once.Do(func() {
		if c.closed != nil {
			close(c.closed)
		}
	})
	return nil
}

type fakeSSHSession struct {
	runFn         func(string) error
	runStarted    chan struct{}
	sessionClosed chan struct{}
	once          sync.Once
	closed        bool
}

func (s *fakeSSHSession) Run(cmd string) error {
	if s.runStarted != nil {
		close(s.runStarted)
		s.runStarted = nil
	}
	if s.runFn != nil {
		return s.runFn(cmd)
	}
	if s.sessionClosed != nil {
		<-s.sessionClosed
	}
	return nil
}

func (s *fakeSSHSession) Close() error {
	s.once.Do(func() {
		s.closed = true
		if s.sessionClosed != nil {
			close(s.sessionClosed)
		}
	})
	return nil
}
