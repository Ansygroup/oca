// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package operationjournal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

type Store struct {
	Root string
}

func NewStore(root string) Store {
	return Store{Root: root}
}

func (s Store) Path(resourceKind, resourceID string) (string, error) {
	if !validKind(resourceKind) {
		return "", errors.New("invalid operation resource kind")
	}
	if !validResourceID(resourceID) {
		return "", errors.New("invalid operation resource ID")
	}
	if !filepath.IsAbs(s.Root) {
		return "", errors.New("operation journal root must be absolute")
	}
	return filepath.Join(s.Root, resourceKind, resourceID+".yaml"), nil
}

func (s Store) Create(record Record) error {
	if err := record.Validate(); err != nil {
		return err
	}
	path, err := s.Path(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		return err
	}
	if err := ensureDirectory(s.Root); err != nil {
		return err
	}
	data, err := yaml.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode operation record: %w", err)
	}
	if err := durableCreate(path, data, 0o600); err != nil {
		return fmt.Errorf("create operation record: %w", err)
	}
	return nil
}

func (s Store) Load(resourceKind, resourceID string) (Record, error) {
	path, err := s.Path(resourceKind, resourceID)
	if err != nil {
		return Record{}, err
	}
	if err := validateDirectory(s.Root); err != nil {
		return Record{}, err
	}
	if err := validateDirectory(filepath.Dir(path)); err != nil {
		return Record{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return Record{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return Record{}, errors.New("operation record must be a regular file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return Record{}, errors.New("operation record permissions are too broad")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Record{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var record Record
	if err := decoder.Decode(&record); err != nil {
		return Record{}, fmt.Errorf("decode operation record: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Record{}, errors.New("decode operation record: trailing data")
	}
	if err := record.Validate(); err != nil {
		return Record{}, fmt.Errorf("validate operation record: %w", err)
	}
	if record.Resource.Kind != resourceKind || record.Resource.ID != resourceID {
		return Record{}, errors.New("operation record resource does not match its path")
	}
	return record, nil
}

func (s Store) Update(record Record, expectedOperationID string) error {
	if err := record.Validate(); err != nil {
		return err
	}
	existing, err := s.Load(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		return err
	}
	if existing.OperationID != expectedOperationID || record.OperationID != expectedOperationID {
		return errors.New("operation ID changed; refusing update")
	}
	if !existing.CreatedAt.Equal(record.CreatedAt) || existing.Action != record.Action {
		return errors.New("immutable operation metadata changed; refusing update")
	}
	if record.UpdatedAt.Before(existing.UpdatedAt) {
		return errors.New("operation update timestamp moved backward")
	}
	path, err := s.Path(record.Resource.Kind, record.Resource.ID)
	if err != nil {
		return err
	}
	data, err := yaml.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode operation record: %w", err)
	}
	if err := durableWrite(path, data, 0o600); err != nil {
		return fmt.Errorf("update operation record: %w", err)
	}
	return nil
}

func (s Store) Remove(resourceKind, resourceID, expectedOperationID string) error {
	record, err := s.Load(resourceKind, resourceID)
	if err != nil {
		return err
	}
	if record.OperationID != expectedOperationID {
		return errors.New("operation ID changed; refusing removal")
	}
	path, err := s.Path(resourceKind, resourceID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func durableCreate(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := ensureDirectory(dir); err != nil {
		return err
	}
	temporary, err := writeTemporary(dir, ".operation-create-*", data, mode)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary) }()
	if err := os.Link(temporary, path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func durableWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := ensureDirectory(dir); err != nil {
		return err
	}
	temporary, err := writeTemporary(dir, ".operation-write-*", data, mode)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary) }()
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func writeTemporary(dir, pattern string, data []byte, mode os.FileMode) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	temporary := file.Name()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return "", err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return "", err
	}
	return temporary, nil
}

func ensureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("operation journal path must be a directory")
	}
	return os.Chmod(path, 0o700)
}

func validateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("operation journal path must be a directory")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return errors.New("operation journal directory permissions are too broad")
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = directory.Close() }()
	return directory.Sync()
}
