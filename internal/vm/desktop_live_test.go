// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"crypto/des"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// Installs the desktop and replaces the VNC password in an explicitly selected
// disposable Multipass VM. Uses the actual vm create workflow and stdin wrapper.
func TestLiveMultipassDesktopProvisioning(t *testing.T) {
	instance := os.Getenv("NOCA_MULTIPASS_DESKTOP_LIVE")
	if instance == "" {
		t.Skip("explicit disposable Multipass VM required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	multipass := NewMultipassClient()
	// A reused disposable VM may still have VNC running with its previous
	// password. Start cold, as vm create does on a newly launched base VM.
	if err := multipass.Exec(ctx, instance, "bash", "-c", `if [ "$(systemctl show --property=LoadState --value noca-vnc.service)" = loaded ]; then sudo -n systemctl stop noca-novnc.service noca-vnc.service; fi`); err != nil {
		t.Fatal(err)
	}
	// VNC authentication uses only the first eight characters. These must
	// differ there, not merely in a suffix, to exercise a real rotation.
	const originalPassword = "old-vnc1-test"
	const rotatedPassword = "new-vnc2-test"
	w := vmCreateWorkflow{
		manager:     &Manager{Multipass: multipass},
		id:          instance,
		username:    "ubuntu",
		vncPassword: originalPassword,
		progress: func(_ CreateProgressKind, _ CreateProgressStage, message string) {
			t.Log(message)
		},
	}
	if err := w.provisionDesktop(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := multipass.Info(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	address := net.JoinHostPort(info.IPv4, "5901")
	assertLiveVNCAuthentication(t, ctx, address, originalPassword, true)
	w.vncPassword = rotatedPassword
	if err := w.configureVNCPassword(ctx, instance); err != nil {
		t.Fatal(err)
	}
	assertLiveVNCAuthentication(t, ctx, address, rotatedPassword, true)
	assertLiveVNCAuthentication(t, ctx, address, originalPassword, false)
	for _, command := range [][]string{
		{"systemctl", "is-active", "--quiet", "noca-vnc.service", "noca-novnc.service"},
		{"bash", "-c", `for attempt in {1..30}; do pgrep -u ubuntu xfce4-session >/dev/null && exit 0; sleep 1; done; exit 1`},
		{"bash", "-c", `set -o pipefail; case "$(uname -m)" in aarch64|arm64) timeout 60 chromium-browser --version | grep -E '^Chromium [0-9]+\.' ;; esac`},
		{"curl", "-q", "--fail", "--silent", "--noproxy", "*", "--max-time", "10", "--retry", "5", "--retry-connrefused", "--retry-delay", "1", "--output", "/dev/null", "http://127.0.0.1:6080/vnc.html"},
	} {
		if err := multipass.Exec(ctx, instance, command...); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("PASS: desktop provisioning, original VNC password accepted before rotation, new password accepted and old password rejected after rotation, Xfce, Chromium version, VNC/noVNC")
}

func assertLiveVNCAuthentication(t *testing.T, ctx context.Context, address, password string, wantAccepted bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		accepted, err := authenticateLiveVNC(ctx, address, password)
		if err == nil {
			if accepted != wantAccepted {
				t.Fatalf("VNC authentication accepted=%t, want %t", accepted, wantAccepted)
			}
			return
		}
		// Allow the newly started service to bind its port. A transport failure
		// must never count as evidence that the old password was rejected.
		if !wantAccepted || ctx.Err() != nil || time.Now().After(deadline) {
			t.Fatal("VNC authentication probe failed:", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Exercise the RFB 3.8 VNC authentication exchange without a GUI client.
// DES is required by this existing VNC protocol; it is not used for new storage.
func authenticateLiveVNC(ctx context.Context, address, password string) (bool, error) {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return false, err
	}
	if err := negotiateLiveVNC(conn); err != nil {
		return false, err
	}
	challenge := make([]byte, 16)
	if _, err := io.ReadFull(conn, challenge); err != nil {
		return false, err
	}
	var key [8]byte
	copy(key[:], password)
	for i := range key {
		key[i] = bits.Reverse8(key[i])
	}
	cipher, err := des.NewCipher(key[:])
	if err != nil {
		return false, err
	}
	cipher.Encrypt(challenge[:8], challenge[:8])
	cipher.Encrypt(challenge[8:], challenge[8:])
	if _, err := conn.Write(challenge); err != nil {
		return false, err
	}
	var result uint32
	if err := binary.Read(conn, binary.BigEndian, &result); err != nil {
		return false, err
	}
	switch result {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("unexpected VNC authentication status %d", result)
	}
}

func negotiateLiveVNC(conn net.Conn) error {
	var greeting [12]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil {
		return err
	}
	if string(greeting[:]) != "RFB 003.008\n" {
		return fmt.Errorf("unexpected VNC protocol %q", greeting)
	}
	if _, err := conn.Write(greeting[:]); err != nil {
		return err
	}
	var count [1]byte
	if _, err := io.ReadFull(conn, count[:]); err != nil {
		return err
	}
	types := make([]byte, int(count[0]))
	if _, err := io.ReadFull(conn, types); err != nil {
		return err
	}
	for _, securityType := range types {
		if securityType == 2 { // VNC password authentication, never "None".
			_, err := conn.Write([]byte{2})
			return err
		}
	}
	return fmt.Errorf("server did not offer VNC password authentication: %v", types)
}

// A real apt failure exercises transport, exit status and host-side evidence
// without modifying installed packages or requiring a network outage.
func TestLiveMultipassDesktopFailureDiagnostics(t *testing.T) {
	instance := os.Getenv("NOCA_MULTIPASS_DESKTOP_LIVE")
	if instance == "" {
		t.Skip("explicit disposable Multipass VM required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const missing = "noca-deliberately-nonexistent-diagnostics-test"
	script := desktopPublicPreamble + "printf 'NOCA_DESKTOP_STAGE=packages\\n'\napt-get install -y " + missing
	output, commandErr := NewMultipassClient().ExecProvisionScript(ctx, instance, script)
	err := reportDesktopProvision(ctx, output, commandErr, nil)
	if err == nil || !strings.Contains(err.Error(), "Unable to locate package "+missing) || !strings.Contains(err.Error(), "exit 100") {
		t.Fatalf("missing apt diagnostics: %v", err)
	}
	contents, readErr := os.ReadFile(desktopFailureLogPath(t, err))
	if readErr != nil || !strings.Contains(string(contents), output) {
		t.Fatalf("missing host-side evidence: %v", readErr)
	}
	t.Log(err)
}
