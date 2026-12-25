// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v3"
)

const KeyReferencePrefix = "NCU1:"

type migrationRecord struct {
	Source     string   `json:"source"`
	State      string   `json:"state"`
	BackupRef  string   `json:"backup_ref"`
	References []string `json:"references,omitempty"`
}

func Inspect(out io.Writer, root, agentConfig string) error {
	paths := []string{"credentials.json", "vms.yaml", "guardrails/api-key", "guardrails/config.yaml", "mcp/servers.yaml", "openshell/gateway/tls/server/tls.key", "openshell/gateway/tls/client/tls.key", "openshell/gateway/jwt/signing.pem"}
	type entry struct {
		Source string `json:"source"`
		State  string `json:"state"`
	}
	entries := []entry{}
	keys, _ := filepath.Glob(filepath.Join(root, "mcp", "auth", "*", "key"))
	keys = append(keys, filepath.Join(root, "mcp", "relay-control", "key"))
	for _, path := range keys {
		name, _ := filepath.Rel(root, path)
		paths = append(paths, name)
	}
	for _, name := range paths {
		entries = append(entries, entry{name, inspectSource(filepath.Join(root, filepath.FromSlash(name)))})
	}
	if agentConfig != "" {
		entries = append(entries, entry{agentConfig, inspectSource(agentConfig)})
	}
	generations, err := (&Store{Root: root}).Generations()
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"sources": entries, "generations": generations, "qualification": "references_detected is local persistence evidence; runtime consumers and remote copies require live verification"})
}

func inspectSource(path string) string {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "absent"
	}
	if err != nil {
		return "inspection_denied"
	}
	if info.Mode()&os.ModeSymlink != 0 {
		raw, err := ReadPrivate(path+".credential-ref", false)
		if err == nil && ValidReference(strings.TrimSpace(string(raw))) {
			return "runtime_reference"
		}
		return "unsafe_link"
	}
	raw, err := ReadPrivate(path, false)
	if err != nil {
		return "inspection_denied"
	}
	name := filepath.Base(path)
	if bytes.HasPrefix(raw, []byte(KeyReferencePrefix)) {
		return "references_detected"
	}
	if name == "api-key" || name == "key" || strings.HasSuffix(name, ".key") || name == "signing.pem" {
		return "migration_required"
	}
	if name == "credentials.json" {
		return "legacy_source_present"
	}
	return inspectDocument(name, raw)
}

func inspectDocument(name string, raw []byte) string {
	var err error
	var doc map[string]any
	if strings.HasSuffix(name, ".toml") {
		err = toml.Unmarshal(raw, &doc)
	} else {
		err = yaml.Unmarshal(raw, &doc)
	}
	if err != nil {
		return "corrupt"
	}
	literal, reference := inspectFields(doc)
	if literal {
		return "migration_required"
	}
	if reference {
		return "references_detected"
	}
	return "no_saved_literals_detected"
}

func inspectFields(node any) (bool, bool) {
	literal, reference := false, false
	switch value := node.(type) {
	case []any:
		for _, child := range value {
			l, r := inspectFields(child)
			literal = literal || l
			reference = reference || r
		}
	case map[string]any:
		for key, child := range value {
			literalValue, referenceValue := inspectField(key, child)
			literal = literal || literalValue
			reference = reference || referenceValue
			l, r := inspectFields(child)
			literal = literal || l
			reference = reference || r
		}
	}
	return literal, reference
}

func MigrateOwned(ctx context.Context, s *Store, agentConfig string) error {
	if err := EnsureDirectory(s.Root); err != nil {
		return err
	}
	lock, err := NewLock(filepath.Join(s.Root, ".credential-migration.lock"))
	if err != nil {
		return err
	}
	ok, err := lock.TryLockContext(ctx, 10000000)
	if err != nil || !ok {
		return ErrUnavailable
	}
	defer func() { _ = lock.Unlock() }()
	if err := migrateGuardrail(ctx, s); err != nil {
		return err
	}
	if err := migrateDocument(ctx, s, filepath.Join(s.Root, "mcp", "servers.yaml"), false); err != nil {
		return err
	}
	if agentConfig != "" {
		if err := migrateDocument(ctx, s, agentConfig, true); err != nil {
			return err
		}
	}
	keys, _ := filepath.Glob(filepath.Join(s.Root, "mcp", "auth", "*", "key"))
	keys = append(keys, filepath.Join(s.Root, "mcp", "relay-control", "key"))
	for _, path := range keys {
		if err := MigrateKeyFile(ctx, s, path, "mcp-key", true); err != nil {
			return err
		}
	}
	return nil
}

func journalPath(s *Store, path string) string {
	sum := sha256.Sum256([]byte(path))
	return filepath.Join(s.Root, "credential-migrations", hex.EncodeToString(sum[:])+".json")
}

func migrateDocument(ctx context.Context, s *Store, path string, isTOML bool) error {
	original, err := ReadPrivate(path, true)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var document map[string]any
	if isTOML {
		err = toml.Unmarshal(original, &document)
	} else {
		err = yaml.Unmarshal(original, &document)
	}
	if err != nil {
		return ErrCorrupt
	}
	refs := []string{}
	changed, err := migrateFields(ctx, s, document, "", &refs)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	backup, err := s.Create(ctx, "migration-backup", path, original)
	if err != nil {
		return err
	}
	record := migrationRecord{path, "destination_verified", backup, refs}
	data, _ := json.Marshal(record)
	if err := WritePrivate(journalPath(s, path), data); err != nil {
		return err
	}
	if isTOML {
		data, err = toml.Marshal(document)
	} else {
		data, err = yaml.Marshal(document)
	}
	if err != nil {
		return ErrCorrupt
	}
	current, err := ReadPrivate(path, false)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, original) {
		return ErrConflict
	}
	if err := WritePrivate(path, data); err != nil {
		return err
	}
	record.State = "reference_committed"
	data, _ = json.Marshal(record)
	return WritePrivate(journalPath(s, path), data)
}

func migrateFields(ctx context.Context, s *Store, node any, prefix string, refs *[]string) (bool, error) {
	switch value := node.(type) {
	case map[string]any:
		return migrateMapFields(ctx, s, value, prefix, refs)
	case []any:
		changed := false
		for index, child := range value {
			update, err := migrateFields(ctx, s, child, prefix+"/"+strconv.Itoa(index), refs)
			if err != nil {
				return false, err
			}
			changed = changed || update
		}
		return changed, nil
	}
	return false, nil
}

func migrateMapFields(ctx context.Context, s *Store, node map[string]any, prefix string, refs *[]string) (bool, error) {
	changed := false
	for key, value := range node {
		location := prefix + "/" + key
		update, err := migrateFields(ctx, s, value, location, refs)
		if err != nil {
			return false, err
		}
		changed = changed || update
		sensitive := sensitiveConfigurationField(key, prefix)
		if !sensitive {
			continue
		}
		literal, ok := value.(string)
		if !ok || literal == "" {
			continue
		}
		if err := migrateLiteral(ctx, s, node, key, location, literal, refs); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

func migrateGuardrail(ctx context.Context, s *Store) error {
	path := filepath.Join(s.Root, "guardrails", "api-key")
	raw, err := ReadPrivate(path, true)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	configPath := filepath.Join(s.Root, "guardrails", "config.yaml")
	configRaw, err := ReadPrivate(configPath, true)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if yaml.Unmarshal(configRaw, &cfg) != nil {
		return ErrCorrupt
	}
	ref, _ := cfg["credential_ref"].(string)
	if ref == "" {
		ref, err = s.Create(ctx, "guardrail", "api-key", []byte(strings.TrimSpace(string(raw))))
		if err != nil {
			return err
		}
	}
	stored, err := s.Read(ctx, ref)
	if err != nil {
		return err
	}
	if !bytes.Equal(stored, []byte(strings.TrimSpace(string(raw)))) {
		return ErrConflict
	}
	if err := requireUnchanged(path, raw); err != nil {
		return err
	}
	if err := requireUnchanged(configPath, configRaw); err != nil {
		return err
	}
	cfg["credential_source"] = "store"
	cfg["credential_ref"] = ref
	data, _ := yaml.Marshal(cfg)
	if err := WritePrivate(configPath, data); err != nil {
		return err
	}
	if err := requireUnchanged(path, raw); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return ErrDenied
	}
	return nil
}

// MigrateKeyFile retains the existing encryption/signing identity and replaces
// only its persistence. The caller must support resolving this marker at runtime.
func MigrateKeyFile(ctx context.Context, s *Store, path, family string, fernet bool) error {
	raw, err := ReadPrivate(path, true)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.HasPrefix(string(raw), KeyReferencePrefix) {
		_, err := s.Read(ctx, strings.TrimSpace(strings.TrimPrefix(string(raw), KeyReferencePrefix)))
		return err
	}
	if fernet {
		decoded, err := base64.URLEncoding.DecodeString(string(raw))
		if err != nil || len(decoded) != 32 {
			return ErrCorrupt
		}
	}
	ref, err := s.Create(ctx, family, path, raw)
	if err != nil {
		return err
	}
	current, err := ReadPrivate(path, false)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, raw) {
		return ErrConflict
	}
	return WritePrivate(path, []byte(KeyReferencePrefix+ref+"\n"))
}

func ResolveKeyFile(ctx context.Context, s *Store, path string) ([]byte, error) {
	raw, err := ReadPrivate(path, false)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(raw), KeyReferencePrefix) {
		return s.Read(ctx, strings.TrimSpace(strings.TrimPrefix(string(raw), KeyReferencePrefix)))
	}
	if Enabled(s.Root) {
		return nil, ErrDenied
	}
	return raw, nil
}

func inspectField(key string, child any) (bool, bool) {
	text, ok := child.(string)
	if !ok || text == "" {
		return false, false
	}
	reference := ValidReference(text)
	switch key {
	case "password", "vnc_password", "service_auth_token", "server_private_key", "api_key", "auth_token", "authorization":
		return true, reference
	}
	return false, reference
}
func sensitiveConfigurationField(key, prefix string) bool {
	switch key {
	case "authorization":
		return strings.Contains(prefix, "/servers/")
	case "api_key":
		return strings.HasPrefix(prefix, "/models/") || prefix == "/parser"
	case "auth_token":
		return prefix == "/services"
	case "password":
		return prefix == "/transfer"
	}
	return false
}

func migrateLiteral(ctx context.Context, s *Store, node map[string]any, key, location, literal string, refs *[]string) error {
	refKey := key + "_ref"
	if existing, ok := node[refKey].(string); ok && existing != "" {
		return ErrConflict
	}
	ref, err := s.Create(ctx, "configuration", location, []byte(literal))
	if err != nil {
		return err
	}
	node[refKey] = ref
	delete(node, key)
	*refs = append(*refs, ref)
	return nil
}

func requireUnchanged(path string, expected []byte) error {
	current, err := ReadPrivate(path, false)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, expected) {
		return ErrConflict
	}
	return nil
}
