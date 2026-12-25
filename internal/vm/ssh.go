// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
)

type Validator interface {
	Validate(context.Context, string, int, string, string) error
}

type sshClient interface {
	NewSession() (sshSession, error)
	Close() error
}

type sshSession interface {
	Run(string) error
	Close() error
}

type sshDialFunc func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error)

type SSHValidator struct {
	Timeout  time.Duration
	DialConn func(context.Context, string, string) (net.Conn, error)
	Dial     sshDialFunc
}

func targetAddress(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (v SSHValidator) Validate(ctx context.Context, host string, port int, username, password string) error {
	return v.validate(ctx, host, port, username, password, managedHostKeyCallback(), nil)
}

// Inspect validates the same SSH connection as Validate and reports the
// algorithms selected by the handshake without executing a remote command.
func (v SSHValidator) Inspect(ctx context.Context, host string, port int, username, password string) (SSHTransportDetails, error) {
	var details SSHTransportDetails
	verify := managedHostKeyCallback()
	callback := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := verify(hostname, remote, key); err != nil {
			return err
		}
		details.HostKeyFingerprint = ssh.FingerprintSHA256(key)
		return nil
	}
	err := v.validate(ctx, host, port, username, password, callback, func(client sshClient) error {
		metadata, ok := client.(interface {
			Algorithms() ssh.NegotiatedAlgorithms
		})
		if !ok {
			return errors.New("SSH negotiated algorithms are unavailable")
		}
		algorithms := metadata.Algorithms()
		details.KeyExchange = algorithms.KeyExchange
		details.HostKey = algorithms.HostKey
		details.ClientToServer = SSHDirectionDetails{Cipher: algorithms.Write.Cipher, MAC: algorithms.Write.MAC}
		details.ServerToClient = SSHDirectionDetails{Cipher: algorithms.Read.Cipher, MAC: algorithms.Read.MAC}
		return nil
	})
	if err != nil {
		return SSHTransportDetails{}, err
	}
	return details, nil
}

type SSHDirectionDetails struct {
	Cipher string `json:"cipher"`
	MAC    string `json:"mac,omitempty"`
}

type SSHTransportDetails struct {
	KeyExchange        string              `json:"key_exchange"`
	HostKey            string              `json:"host_key"`
	HostKeyFingerprint string              `json:"host_key_fingerprint"`
	ClientToServer     SSHDirectionDetails `json:"client_to_server"`
	ServerToClient     SSHDirectionDetails `json:"server_to_client"`
}

func (v SSHValidator) validate(ctx context.Context, host string, port int, username, password string, hostKeyCallback ssh.HostKeyCallback, inspect func(sshClient) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	target := targetAddress(host, port)
	var cancel context.CancelFunc
	ctx, cancel = contextForTimeout(ctx, v.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}

	dial := v.dial()
	client, err := dial(ctx, "tcp", target, &ssh.ClientConfig{
		User:              username,
		Auth:              passwordAuthMethods(password),
		HostKeyCallback:   hostKeyCallback,
		HostKeyAlgorithms: ManagedHostKeyAlgorithms(host, port),
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ssh validate %s: %w", target, err)
	}
	defer func() {
		_ = client.Close()
	}()
	if inspect != nil {
		if err := inspect(client); err != nil {
			return err
		}
	}

	session, err := sessionWithContext(ctx, client)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ssh session %s: %w", target, err)
	}
	defer func() {
		_ = session.Close()
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func passwordAuthMethods(password string) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.Password(password),
		ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			return answers, nil
		}),
	}
}

func contextForTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return ctx, func() {
			// No derived context or timer exists when the timeout is disabled, so there is nothing to cancel.
		}
	}
	return context.WithTimeout(ctx, timeout)
}

func sessionWithContext(ctx context.Context, client sshClient) (sshSession, error) {
	type result struct {
		session sshSession
		err     error
	}

	ch := make(chan result, 1)
	go func() {
		session, err := client.NewSession()
		ch <- result{session: session, err: err}
	}()

	select {
	case res := <-ch:
		return res.session, res.err
	case <-ctx.Done():
		_ = client.Close()
		res := <-ch
		if res.err != nil {
			return nil, ctx.Err()
		}
		_ = res.session.Close()
		return nil, ctx.Err()
	}
}

func runWithContext(ctx context.Context, session sshSession, client sshClient, cmd string) error {
	type result struct {
		err error
	}

	ch := make(chan result, 1)
	go func() {
		ch <- result{err: session.Run(cmd)}
	}()

	select {
	case res := <-ch:
		return res.err
	case <-ctx.Done():
		_ = session.Close()
		_ = client.Close()
		res := <-ch
		if res.err != nil {
			return ctx.Err()
		}
		return ctx.Err()
	}
}

func (v SSHValidator) dial() sshDialFunc {
	if v.Dial != nil {
		return v.Dial
	}
	return func(ctx context.Context, network, addr string, config *ssh.ClientConfig) (sshClient, error) {
		conn, err := v.dialConn()(ctx, network, addr)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			return nil, err
		}
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.Close()
			case <-done:
			}
		}()

		clientConn, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		return realSSHClient{Client: ssh.NewClient(clientConn, chans, reqs)}, nil
	}
}

func (v SSHValidator) dialConn() func(context.Context, string, string) (net.Conn, error) {
	if v.DialConn != nil {
		return v.DialConn
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, addr)
	}
}

type realSSHClient struct {
	Client *ssh.Client
}

func (c realSSHClient) rawClient() *ssh.Client {
	return c.Client
}

func (c realSSHClient) Algorithms() ssh.NegotiatedAlgorithms {
	return c.Client.Conn.(ssh.AlgorithmsConnMetadata).Algorithms()
}

func (c realSSHClient) NewSession() (sshSession, error) {
	session, err := c.Client.NewSession()
	if err != nil {
		return nil, err
	}
	return realSSHSession{Session: session}, nil
}

func (c realSSHClient) Close() error {
	return c.Client.Close()
}

type realSSHSession struct {
	Session *ssh.Session
}

func (s realSSHSession) Run(cmd string) error {
	return s.Session.Run(cmd)
}

func (s realSSHSession) Close() error {
	return s.Session.Close()
}
