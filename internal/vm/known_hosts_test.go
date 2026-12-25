// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/internal/config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type testSSHAddr string

func (a testSSHAddr) Network() string { return "tcp" }
func (a testSSHAddr) String() string  { return string(a) }

func newTestSSHPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatalf("NewSignerFromKey() error = %v", err)
	}
	return signer.PublicKey()
}

func TestManagedHostKeyCallbackPersistsFirstUse(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	key := newTestSSHPublicKey(t)
	addr := "10.0.0.10:2222"
	cb := managedHostKeyCallback()

	if err := cb(addr, testSSHAddr(addr), key); err != nil {
		t.Fatalf("callback() error = %v", err)
	}

	contents, err := os.ReadFile(config.KnownHostsPath())
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	want := knownhosts.Line([]string{addr}, key) + "\n"
	if string(contents) != want {
		t.Fatalf("known_hosts contents = %q, want %q", string(contents), want)
	}

	info, err := os.Stat(config.KnownHostsPath())
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("known_hosts mode = %o, want %o", got, 0o600)
	}
	dirInfo, err := os.Stat(filepath.Dir(config.KnownHostsPath()))
	if err != nil {
		t.Fatalf("Stat(dir) error = %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("known_hosts dir mode = %o, want %o", got, 0o700)
	}
}

func TestManagedHostKeyCallbackAcceptsRepeatedSameKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	key := newTestSSHPublicKey(t)
	addr := "10.0.0.10:2222"
	cb := managedHostKeyCallback()

	if err := cb(addr, testSSHAddr(addr), key); err != nil {
		t.Fatalf("first callback() error = %v", err)
	}
	if err := managedHostKeyCallback()(addr, testSSHAddr(addr), key); err != nil {
		t.Fatalf("second callback() error = %v", err)
	}

	contents, err := os.ReadFile(config.KnownHostsPath())
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	want := knownhosts.Line([]string{addr}, key) + "\n"
	if string(contents) != want {
		t.Fatalf("known_hosts contents = %q, want %q", string(contents), want)
	}
}

func TestManagedHostKeyCallbackRejectsMismatchedKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	addr := "10.0.0.10:2222"
	firstKey := newTestSSHPublicKey(t)
	secondKey := newTestSSHPublicKey(t)
	cb := managedHostKeyCallback()

	if err := cb(addr, testSSHAddr(addr), firstKey); err != nil {
		t.Fatalf("first callback() error = %v", err)
	}
	err := cb(addr, testSSHAddr(addr), secondKey)
	if err == nil {
		t.Fatal("callback() error = nil, want mismatch failure")
	}
	if !strings.Contains(err.Error(), "key mismatch") {
		t.Fatalf("callback() error = %v, want mismatch", err)
	}

	contents, err := os.ReadFile(config.KnownHostsPath())
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	want := knownhosts.Line([]string{addr}, firstKey) + "\n"
	if string(contents) != want {
		t.Fatalf("known_hosts contents = %q, want %q", string(contents), want)
	}
}

func TestSSHValidatorValidateUsesManagedHostKeyCallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	key := newTestSSHPublicKey(t)
	addr := "10.0.0.10:2222"
	validator := SSHValidator{
		Dial: func(ctx context.Context, network, target string, config *ssh.ClientConfig) (sshClient, error) {
			if config.HostKeyCallback == nil {
				t.Fatal("config.HostKeyCallback = nil")
			}
			if err := config.HostKeyCallback(target, testSSHAddr(target), key); err != nil {
				return nil, err
			}
			return &fakeSSHClient{session: &fakeSSHSession{}}, nil
		},
	}

	if err := validator.Validate(context.Background(), "10.0.0.10", 2222, "ubuntu", "secret"); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	contents, err := os.ReadFile(config.KnownHostsPath())
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	want := knownhosts.Line([]string{addr}, key) + "\n"
	if string(contents) != want {
		t.Fatalf("known_hosts contents = %q, want %q", string(contents), want)
	}
}

func TestSSHDesktopProvisionerUsesManagedHostKeyCallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	key := newTestSSHPublicKey(t)
	addr := "10.0.0.10:22"
	provisioner := SSHDesktopProvisioner{
		Dial: func(ctx context.Context, network, target string, config *ssh.ClientConfig) (sshClient, error) {
			if config.HostKeyCallback == nil {
				t.Fatal("config.HostKeyCallback = nil")
			}
			if err := config.HostKeyCallback(target, testSSHAddr(target), key); err != nil {
				return nil, err
			}
			return fakeSSHProvisionClient{}, nil
		},
		RunCommand: func(_ context.Context, _ sshClient, cmd string) (string, error) {
			switch cmd {
			case "cat /etc/os-release":
				return "ID=debian\nVERSION_ID=12", nil
			case `printf '%s\n' "$HOME"`:
				return "/srv/users/ubuntu\n", nil
			default:
				return "", nil
			}
		},
		RunCommandWithStdin: func(context.Context, sshClient, string, io.Reader) (string, error) {
			return "", nil
		},
	}

	result, err := provisioner.Provision(context.Background(), AddOptions{
		Address:  "10.0.0.10",
		Port:     22,
		Username: "ubuntu",
		Password: "ssh-secret",
	})
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if result.DesktopType != "vnc" || result.DesktopHost != "10.0.0.10" || result.DesktopPort != defaultVNCPort || result.DesktopWebURL != "http://10.0.0.10:6080/vnc.html?autoconnect=true&resize=scale" {
		t.Fatalf("Provision() result = %#v, want VNC desktop metadata", result)
	}

	contents, err := os.ReadFile(config.KnownHostsPath())
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	want := knownhosts.Line([]string{addr}, key) + "\n"
	if string(contents) != want {
		t.Fatalf("known_hosts contents = %q, want %q", string(contents), want)
	}
}
