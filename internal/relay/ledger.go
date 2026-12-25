// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // Pure-Go driver keeps release builds CGO-free.
)

type Ledger struct {
	Db     *sql.DB
	Key    []byte
	Signer ed25519.PrivateKey
	Hooks  Hooks
}
type LedgerTx struct {
	Conn *sql.Conn
	Key  []byte
	Ctx  context.Context
}

func OpenLedger(ctx context.Context, registry string) (*Ledger, error) {
	dir, err := RegistryDirectory(registry)
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "relay-control")
	key, err := LoadKey(ctx, dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "authorization.sqlite3")
	if err = ensureLedgerFiles(path); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "_pragma=busy_timeout(10000)&_pragma=secure_delete(ON)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Ledger{Db: db, Key: key}
	_, err = s.Transaction(ctx, s.initialize)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func ensureLedgerFiles(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		if err = f.Close(); err != nil {
			return err
		}
	} else if !os.IsExist(err) {
		return err
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if err := CheckPrivate(path+suffix, false); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *Ledger) initialize(tx *LedgerTx) (value, error) {
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS records(kind TEXT, id TEXT, payload BLOB, PRIMARY KEY(kind,id))",
		"CREATE TABLE IF NOT EXISTS nonces(scope TEXT, generation TEXT, nonce TEXT, issued REAL, PRIMARY KEY(scope,generation,nonce))",
	} {
		if _, err := tx.Conn.ExecContext(tx.Ctx, statement); err != nil {
			return nil, err
		}
	}
	v, err := tx.Get("meta", "signing-key")
	if err != nil {
		return nil, err
	}
	if v == nil {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		v = value{"key": base64.StdEncoding.EncodeToString(key.Seed())}
		if err = tx.Put("meta", "signing-key", v); err != nil {
			return nil, err
		}
	}
	seed, err := base64.StdEncoding.Strict().DecodeString(Text(v["key"]))
	if err != nil || len(seed) != 32 {
		return nil, Failure("relay_store_corrupt")
	}
	s.Signer = ed25519.NewKeyFromSeed(seed)
	return nil, nil
}

func (s *Ledger) Transaction(ctx context.Context, fn func(*LedgerTx) (value, error)) (value, error) {
	conn, err := s.Db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return nil, err
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }() // No-op after a successful commit.
	v, err := fn(&LedgerTx{Conn: conn, Key: s.Key, Ctx: ctx})
	if err != nil {
		return nil, err
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	return v, err
}

func (t *LedgerTx) Get(kind, id string) (value, error) {
	var encrypted []byte
	err := t.Conn.QueryRowContext(t.Ctx, "SELECT payload FROM records WHERE kind=? AND id=?", kind, id).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t.unpack(kind, id, encrypted)
}
func (t *LedgerTx) unpack(kind, id string, encrypted []byte) (value, error) {
	plain, err := Unseal(t.Key, encrypted)
	if err != nil {
		return nil, err
	}
	v, err := Decode(plain)
	record := Object(v)
	if err != nil || record["kind"] != kind || record["id"] != id || Object(record["value"]) == nil {
		return nil, Failure("relay_store_corrupt")
	}
	return Object(record["value"]), nil
}
func (t *LedgerTx) Put(kind, id string, v value) error {
	b, err := Canonical(value{"kind": kind, "id": id, "value": v})
	if err != nil {
		return err
	}
	b, err = Seal(t.Key, b)
	if err != nil {
		return err
	}
	_, err = t.Conn.ExecContext(t.Ctx, "INSERT OR REPLACE INTO records VALUES(?,?,?)", kind, id, b)
	return err
}
func (t *LedgerTx) Remove(kind, id string) error {
	_, err := t.Conn.ExecContext(t.Ctx, "DELETE FROM records WHERE kind=? AND id=?", kind, id)
	return err
}
func (t *LedgerTx) Rows(kind string) (map[string]value, error) {
	rows, err := t.Conn.QueryContext(t.Ctx, "SELECT id,payload FROM records WHERE kind=?", kind)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := map[string]value{}
	for rows.Next() {
		var id string
		var payload []byte
		if err = rows.Scan(&id, &payload); err != nil {
			return nil, err
		}
		v, err := t.unpack(kind, id, payload)
		if err != nil {
			return nil, err
		}
		result[id] = v
	}
	return result, rows.Err()
}
func Now() float64 { return float64(time.Now().UnixNano()) / 1e9 }
func ActiveScope(t *LedgerTx, id string, bound bool) (value, error) {
	scope, err := t.Get("scope", id)
	if err != nil {
		return nil, err
	}
	if scope == nil || scope["revoked"] == true || Number(scope["expires"]) < Now() {
		return nil, Failure("relay_access_denied")
	}
	relay, err := t.Get("relay", Text(scope["target"]))
	if err != nil {
		return nil, err
	}
	if relay == nil || Number(relay["expires"]) < Now() || relay["epoch"] != scope["epoch"] {
		return nil, Failure("relay_unavailable")
	}
	if bound && Object(scope["identity"]) == nil {
		return nil, Failure("relay_not_bound")
	}
	return scope, nil
}
