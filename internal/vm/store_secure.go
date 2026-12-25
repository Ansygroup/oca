// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ansy/oca/internal/credentials"
	"go.yaml.in/yaml/v3"
)

var ErrCredentialMigrationRequired = errors.New("VM credentials require explicit migration: run noca credentials migrate")

func (s *Store) ResolveCredentials(record Record) (Record, error) {
	if s.Secrets == nil {
		return record, nil
	}
	if record.CredentialRef == "" {
		return Record{}, ErrCredentialMigrationRequired
	}
	raw, err := s.Secrets.Read(context.Background(), record.CredentialRef)
	if err != nil {
		return Record{}, err
	}
	var value vmCredentials
	if json.Unmarshal(raw, &value) != nil {
		return Record{}, credentials.ErrCorrupt
	}
	applyRecordCredentials(&record, value)
	return record, nil
}

func (s *Store) saveSecureLocked(records []Record) error {
	if err := s.requireMigratedCredentials(); err != nil {
		return err
	}
	old, _, err := s.loadLocked()
	if err != nil {
		return err
	}
	oldRefs := map[string]string{}
	for _, record := range old {
		oldRefs[record.ID] = record.CredentialRef
	}
	metadata, active, err := s.prepareSecureRecords(records, oldRefs)
	if err != nil {
		return err
	}
	removed := []string{}
	for _, ref := range oldRefs {
		if ref != "" && !active[ref] {
			removed = append(removed, ref)
		}
	}
	if err := s.queueCredentialCleanup(removed); err != nil {
		return err
	}
	data, err := yaml.Marshal(registryFile{VMs: metadata})
	if err != nil {
		return errors.New("encode VM metadata failed")
	}
	if err := credentials.WritePrivate(s.path, data); err != nil {
		return err
	}
	return s.cleanupSecureLocked(active)
}

func (s *Store) requireMigratedCredentials() error {
	if s.migrating {
		return nil
	}
	if _, err := os.Lstat(s.credentialsPath); err == nil {
		return ErrCredentialMigrationRequired
	} else if !os.IsNotExist(err) {
		return err
	}
	legacy, _, err := NewFileStore(s.path).loadLocked()
	if err != nil {
		return err
	}
	for _, record := range legacy {
		if record.CredentialRef == "" && !credentialsFromRecord(record).empty() {
			return ErrCredentialMigrationRequired
		}
	}
	return nil
}

func (s *Store) prepareSecureRecords(records []Record, oldRefs map[string]string) ([]Record, map[string]bool, error) {
	metadata := make([]Record, len(records))
	active := map[string]bool{}
	for index, record := range records {
		if record.ID == "" {
			return nil, nil, errors.New("VM ID is required")
		}
		ref, err := s.referenceForRecord(record, oldRefs[record.ID])
		if err != nil {
			return nil, nil, err
		}
		record.CredentialRef = ref
		clearRecordCredentials(&record)
		metadata[index] = record
		if ref != "" {
			active[ref] = true
		}
	}
	return metadata, active, nil
}

func (s *Store) referenceForRecord(record Record, previous string) (string, error) {
	value := credentialsFromRecord(record)
	if value.empty() {
		if record.CredentialRef != "" {
			return record.CredentialRef, nil
		}
		return previous, nil
	}
	raw, _ := json.Marshal(value)
	if previous != "" {
		actual, err := s.Secrets.Read(context.Background(), previous)
		if err != nil {
			return "", err
		}
		if bytes.Equal(actual, raw) {
			return previous, nil
		}
	}
	return s.Secrets.Create(context.Background(), "vm", record.ID, raw)
}

func (s *Store) queueCredentialCleanup(removed []string) error {
	if len(removed) == 0 {
		return nil
	}
	if raw, err := credentials.ReadPrivate(s.cleanupPath(), false); err == nil {
		var previous []string
		if json.Unmarshal(raw, &previous) != nil {
			return credentials.ErrCorrupt
		}
		removed = append(previous, removed...)
	} else if !os.IsNotExist(err) {
		return err
	}
	seen := map[string]bool{}
	unique := removed[:0]
	for _, ref := range removed {
		if !seen[ref] {
			unique = append(unique, ref)
			seen[ref] = true
		}
	}
	pending, _ := json.Marshal(unique)
	return credentials.WritePrivate(s.cleanupPath(), pending)
}

func (s *Store) cleanupPath() string {
	return filepath.Join(filepath.Dir(s.path), "vm-credential-cleanup.json")
}

func (s *Store) cleanupSecureLocked(active map[string]bool) error {
	raw, err := credentials.ReadPrivate(s.cleanupPath(), false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var pending []string
	if json.Unmarshal(raw, &pending) != nil {
		return credentials.ErrCorrupt
	}
	var remaining []string
	for _, ref := range pending {
		if active[ref] {
			continue
		}
		if err := s.Secrets.Delete(context.Background(), ref); err != nil {
			remaining = append(remaining, ref)
		}
	}
	if len(remaining) > 0 {
		raw, _ := json.Marshal(remaining)
		if err := credentials.WritePrivate(s.cleanupPath(), raw); err != nil {
			return err
		}
		return errors.New("VM metadata committed; credential cleanup pending: run credentials migrate")
	}
	if err := os.Remove(s.cleanupPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// MigrateCredentials preserves passwords and remote identity. It only moves
// persistence, retaining an encrypted recovery copy until explicit retirement.
func (s *Store) MigrateCredentials(ctx context.Context) error {
	if s.Secrets == nil {
		s.Secrets = &credentials.Store{Root: filepath.Dir(s.path)}
	}
	return s.withLock(func() error { return s.migrateCredentialsLocked(ctx) })
}

func (s *Store) migrateCredentialsLocked(ctx context.Context) error {
	s.migrating = true
	defer func() { s.migrating = false }()
	records, _, err := NewFileStore(s.path).loadLocked()
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return s.retireLegacyCredentialFile(ctx)
	}
	for _, record := range records {
		if record.CredentialRef == "" && !credentialsFromRecord(record).empty() {
			return s.migrateCredentialRecords(ctx, records)
		}
	}
	active := map[string]bool{}
	for _, record := range records {
		active[record.CredentialRef] = true
	}
	if err := s.cleanupSecureLocked(active); err != nil {
		return fmt.Errorf("credential cleanup: %w", err)
	}
	// Interrupted after metadata commit: verify every reference before cleanup.
	if _, err := os.Lstat(s.credentialsPath); err == nil {
		if err := s.verifyCredentialRecords(records); err != nil {
			return err
		}
		if _, err := credentials.ReadPrivate(s.credentialsPath, true); err != nil {
			return err
		}
		return s.retireLegacyCredentialFile(ctx)
	}
	return nil
}

func (s *Store) verifyCredentialRecords(records []Record) error {
	for _, record := range records {
		if _, err := s.ResolveCredentials(record); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrateCredentialRecords(ctx context.Context, records []Record) error {
	backup, _ := json.Marshal(records)
	backupRef, err := s.Secrets.Create(ctx, "migration-backup", "vm-registry", backup)
	if err != nil {
		return err
	}
	journalPath := filepath.Join(filepath.Dir(s.path), "vm-credential-migration.json")
	journal, _ := json.Marshal(map[string]string{"state": "destination_staging", "backup_ref": backupRef})
	if err := credentials.WritePrivate(journalPath, journal); err != nil {
		return err
	}
	if err := s.saveSecureLocked(records); err != nil {
		return err
	}
	migrated, _, err := s.loadLocked()
	if err != nil {
		return err
	}
	if err := s.verifyCredentialRecords(migrated); err != nil {
		return err
	}
	if _, err := credentials.ReadPrivate(s.credentialsPath, true); err == nil {
		if err := os.Remove(s.credentialsPath); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	journal, _ = json.Marshal(map[string]string{"state": "complete", "backup_ref": backupRef})
	return credentials.WritePrivate(journalPath, journal)
}

func (s *Store) retireLegacyCredentialFile(ctx context.Context) error {
	raw, err := credentials.ReadPrivate(s.credentialsPath, true)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// This also covers orphan entries and recovery after metadata was already
	// committed. Keep their bytes recoverable until explicit backup retirement.
	backup, err := s.Secrets.Create(ctx, "migration-backup", "vm-legacy-file", raw)
	if err != nil {
		return err
	}
	journalPath := filepath.Join(filepath.Dir(s.path), "vm-credential-migration.json")
	journal, _ := json.Marshal(map[string]string{"state": "destination_verified", "backup_ref": backup})
	if err := credentials.WritePrivate(journalPath, journal); err != nil {
		return err
	}
	if err := os.Remove(s.credentialsPath); err != nil {
		return err
	}
	journal, _ = json.Marshal(map[string]string{"state": "complete", "backup_ref": backup})
	return credentials.WritePrivate(journalPath, journal)
}
