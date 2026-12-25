// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// systemdBackend uses OS-managed encryption keys, never a sibling plaintext key.
// Root uses the system host key; non-root requires systemd's --user support.
type systemdBackend struct{ Root string }

func systemdCommand(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	if runtime.GOOS != "linux" {
		return nil, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if os.Geteuid() != 0 {
		args = append([]string{"--user"}, args...)
	}
	cmd := exec.CommandContext(ctx, "systemd-creds", args...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = io.Discard
	var output limitedBuffer
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, ErrUnavailable
	}
	return output.Bytes(), nil
}

type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > 2*MaxBytes {
		return 0, ErrCorrupt
	}
	return b.Buffer.Write(data)
}

func (s *systemdBackend) path(ref string) (string, string) {
	hash := sha256.Sum256([]byte(ref))
	name := "ncu-" + hex.EncodeToString(hash[:])
	return filepath.Join(s.Root, name+".cred"), name
}

func (s *systemdBackend) Probe(ctx context.Context) error {
	id, err := randomID()
	if err != nil {
		return ErrUnavailable
	}
	ref := "probe:" + id
	value := []byte(id)
	if err := s.Create(ctx, ref, value); err != nil {
		return err
	}
	defer func() { _ = s.Delete(ctx, ref) }()
	actual, err := s.Read(ctx, ref)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, value) {
		return ErrCorrupt
	}
	return nil
}

func (s *systemdBackend) Create(ctx context.Context, ref string, value []byte) error {
	path, name := s.path(ref)
	if _, err := os.Lstat(path); err == nil {
		return ErrConflict
	} else if !os.IsNotExist(err) {
		return ErrDenied
	}
	keyMode := "auto"
	if os.Geteuid() == 0 {
		keyMode = "host"
	}
	encrypted, err := systemdCommand(ctx, value, "encrypt", "--name="+name, "--with-key="+keyMode, "-", "-")
	if err != nil {
		return err
	}
	return WritePrivate(path, encrypted)
}

func (s *systemdBackend) Read(ctx context.Context, ref string) ([]byte, error) {
	path, name := s.path(ref)
	encrypted, err := readPrivateLimit(path, false, 2*MaxBytes)
	if os.IsNotExist(err) {
		return nil, ErrMissing
	}
	if err != nil {
		return nil, err
	}
	return systemdCommand(ctx, encrypted, "decrypt", "--name="+name, "-", "-")
}

func (s *systemdBackend) Delete(_ context.Context, ref string) error {
	path, _ := s.path(ref)
	if _, err := readPrivateLimit(path, false, 2*MaxBytes); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return ErrDenied
	}
	return nil
}
