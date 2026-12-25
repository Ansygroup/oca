// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ansy/oca/internal/config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func managedHostKeyCallback() ssh.HostKeyCallback {
	path := config.KnownHostsPath()
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := ensureKnownHostsStore(path); err != nil {
			return fmt.Errorf("prepare host key trust store %s: %w", path, err)
		}

		verify, err := knownhosts.New(path)
		if err != nil {
			return fmt.Errorf("load host key trust store %s: %w", path, err)
		}
		if err := verify(hostname, remote, key); err == nil {
			return nil
		} else {
			var keyErr *knownhosts.KeyError
			if !errors.As(err, &keyErr) || len(keyErr.Want) != 0 {
				return err
			}
		}

		address := callbackAddress(hostname, remote)
		if address == "" {
			return fmt.Errorf("store host key: missing address")
		}
		if err := appendKnownHost(path, address, key); err != nil {
			return fmt.Errorf("store host key for %s: %w", address, err)
		}
		return nil
	}
}

func ManagedHostKeyCallback() ssh.HostKeyCallback {
	return managedHostKeyCallback()
}

// ManagedHostKeyAlgorithms prefers the key types in this address's trust-store
// entries. Without this, a multi-key server can negotiate a different key type
// than an out-of-band pin. Verification remains mandatory in the callback.
func ManagedHostKeyAlgorithms(host string, port int) []string {
	data, err := os.ReadFile(config.KnownHostsPath())
	if err != nil {
		return nil // The callback reports trust-store errors, or performs TOFU.
	}
	address := knownhosts.Normalize(targetAddress(host, port))
	var algorithms []string
	for len(data) > 0 {
		marker, hosts, key, _, rest, err := ssh.ParseKnownHosts(data)
		if err != nil {
			break // Leave malformed-entry rejection to the verification callback.
		}
		data = rest
		if marker == "" && slices.Contains(hosts, address) {
			algorithms = append(algorithms, trustedKeyAlgorithms(key)...)
		}
	}
	return algorithms
}

func trustedKeyAlgorithms(key ssh.PublicKey) []string {
	if key.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512}
	}
	return []string{key.Type()}
}

// TrustHostKey pins a public key obtained through a trusted, out-of-band channel.
// It never replaces a different key already trusted for this address.
func TrustHostKey(host string, port int, key ssh.PublicKey) error {
	if strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \t\r\n,[]*?!|/#") || port < 1 || port > 65535 || key == nil {
		return errors.New("a host, port between 1 and 65535, and SSH public key are required")
	}
	address := targetAddress(host, port)
	return managedHostKeyCallback()(address, pinnedSSHAddress(address), key)
}

type pinnedSSHAddress string

func (a pinnedSSHAddress) Network() string { return "tcp" }
func (a pinnedSSHAddress) String() string  { return string(a) }

func callbackAddress(hostname string, remote net.Addr) string {
	if hostname != "" {
		return hostname
	}
	if remote != nil {
		return remote.String()
	}
	return ""
}

func ensureKnownHostsStore(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func appendKnownHost(path, address string, key ssh.PublicKey) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	if _, err := fmt.Fprintln(f, knownhosts.Line([]string{address}, key)); err != nil {
		return err
	}
	return f.Chmod(0o600)
}
