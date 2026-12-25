// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package credentials owns versioned secret references. Configuration and journals
// contain references only. Backend errors deliberately exclude provider output.
package credentials

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"ansy/oca/internal/config"
)

var (
	ErrMissing     = errors.New("credential_missing")
	ErrLocked      = errors.New("credential_locked")
	ErrUnavailable = errors.New("credential_backend_unavailable")
	ErrDenied      = errors.New("credential_access_denied")
	ErrCorrupt     = errors.New("credential_corrupt")
	ErrConflict    = errors.New("credential_conflict")
	ErrUnsupported = errors.New("credential_backend_unsupported")
)

const MaxBytes = 1024 * 1024

var referencePattern = regexp.MustCompile(`^ncu1:[a-f0-9]{32}:[a-z][a-z0-9_-]{0,31}:[a-f0-9]{64}:[a-f0-9]{32}$`)
var familyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

type Backend interface {
	Read(context.Context, string) ([]byte, error)
	Create(context.Context, string, []byte) error
	Delete(context.Context, string) error
	Probe(context.Context) error
}

type Config struct {
	Version   int    `json:"version"`
	Backend   string `json:"backend"`
	Namespace string `json:"namespace"`
}

type Store struct {
	Root    string
	Backend Backend // Dependency injection for contract tests and embedded callers.
}

func DefaultRoot() string { return config.Dir() }

func Default() *Store                { return &Store{Root: DefaultRoot()} }
func ValidReference(ref string) bool { return referencePattern.MatchString(ref) }

func (s *Store) Configure(ctx context.Context, backend string) (Config, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if backend != "secret-service" && backend != "systemd" {
		return Config{}, ErrUnsupported
	}
	if err := EnsureDirectory(s.Root); err != nil {
		return Config{}, err
	}
	lock, err := NewLock(filepath.Join(s.Root, ".credential-config.lock"))
	if err != nil {
		return Config{}, err
	}
	ok, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil || !ok {
		return Config{}, ErrUnavailable
	}
	defer func() { _ = lock.Unlock() }()
	existing, err := s.Configuration()
	if err == nil {
		if existing.Backend != backend {
			return Config{}, ErrConflict
		}
		return existing, nil
	}
	if !errors.Is(err, ErrMissing) {
		return Config{}, err
	}
	namespace, err := randomID()
	if err != nil {
		return Config{}, ErrUnavailable
	}
	cfg := Config{Version: 1, Backend: backend, Namespace: namespace}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if err := WritePrivate(filepath.Join(s.Root, "credential-store.json"), append(data, '\n')); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (s *Store) Configuration() (Config, error) {
	data, err := ReadPrivate(filepath.Join(s.Root, "credential-store.json"), false)
	if os.IsNotExist(err) {
		return Config{}, ErrMissing
	}
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if json.Unmarshal(data, &cfg) != nil || cfg.Version != 1 || len(cfg.Namespace) != 32 {
		return Config{}, ErrCorrupt
	}
	if _, err := hex.DecodeString(cfg.Namespace); err != nil {
		return Config{}, ErrCorrupt
	}
	if cfg.Backend != "secret-service" && cfg.Backend != "systemd" {
		return Config{}, ErrUnsupported
	}
	return cfg, nil
}

func (s *Store) configured(ctx context.Context, create bool) (Config, Backend, error) {
	cfg, err := s.Configuration()
	if errors.Is(err, ErrMissing) && create {
		backend := s.Backend
		if backend == nil {
			backend = newSecretService()
		}
		if err := backend.Probe(ctx); err != nil {
			return Config{}, nil, err
		}
		cfg, err = s.Configure(ctx, "secret-service")
	}
	if err != nil {
		return Config{}, nil, err
	}
	if s.Backend != nil {
		return cfg, s.Backend, nil
	}
	var backend Backend
	switch cfg.Backend {
	case "secret-service":
		backend = newSecretService()
	case "systemd":
		backend = &systemdBackend{Root: filepath.Join(s.Root, "encrypted-credentials")}
	}
	return cfg, backend, nil
}

func (s *Store) Create(ctx context.Context, family, resource string, value []byte) (string, error) {
	if !familyPattern.MatchString(family) || resource == "" || len(value) == 0 || len(value) > MaxBytes {
		return "", ErrCorrupt
	}
	cfg, backend, err := s.configured(ctx, true)
	if err != nil {
		return "", err
	}
	generation, err := randomID()
	if err != nil {
		return "", ErrUnavailable
	}
	id := sha256.Sum256([]byte(resource))
	ref := "ncu1:" + cfg.Namespace + ":" + family + ":" + hex.EncodeToString(id[:]) + ":" + generation
	// Record intent before the backend call: a lost acknowledgement must leave a
	// recoverable reference, without placing the secret in the journal.
	if err := s.recordGeneration(ref, "staging"); err != nil {
		return "", err
	}
	if err := backend.Create(ctx, ref, value); err != nil {
		return "", err
	}
	actual, err := backend.Read(ctx, ref)
	if err != nil {
		return "", err
	} // Keep staged generation for recovery; never destroy a possibly committed value.
	if string(actual) != string(value) {
		return "", ErrCorrupt
	}
	if err := s.recordGeneration(ref, "verified"); err != nil {
		return "", err
	}
	return ref, nil
}

func (s *Store) backendFor(ctx context.Context, ref string) (Backend, error) {
	if !ValidReference(ref) {
		return nil, ErrCorrupt
	}
	cfg, backend, err := s.configured(ctx, false)
	if err != nil {
		return nil, err
	}
	if strings.Split(ref, ":")[1] != cfg.Namespace {
		return nil, ErrDenied
	}
	return backend, nil
}

func (s *Store) Read(ctx context.Context, ref string) ([]byte, error) {
	backend, err := s.backendFor(ctx, ref)
	if err != nil {
		return nil, err
	}
	value, err := backend.Read(ctx, ref)
	if err != nil {
		return nil, err
	}
	if len(value) == 0 || len(value) > MaxBytes {
		return nil, ErrCorrupt
	}
	return value, nil
}

func (s *Store) Delete(ctx context.Context, ref string) error {
	backend, err := s.backendFor(ctx, ref)
	if err != nil {
		return err
	}
	if err := backend.Delete(ctx, ref); err != nil {
		return err
	}
	return s.recordGeneration(ref, "deleted")
}

func (s *Store) Probe(ctx context.Context) error {
	_, backend, err := s.configured(ctx, false)
	if err != nil {
		return err
	}
	return backend.Probe(ctx)
}

func randomID() (string, error) {
	var value [16]byte
	_, err := rand.Read(value[:])
	return hex.EncodeToString(value[:]), err
}

// Enabled is true by default on Linux. An explicit configured store also enables
// references on other hosts; there is no implicit plaintext backend.
func Enabled(root string) bool {
	if runtime.GOOS == "linux" {
		return true
	}
	_, err := os.Lstat(filepath.Join(root, "credential-store.json"))
	return err == nil
}
