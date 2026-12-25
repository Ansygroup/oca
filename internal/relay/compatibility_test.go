// SPDX-License-Identifier: Apache-2.0
package relay

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func pythonVectors(t *testing.T) value {
	t.Helper()
	data, err := os.ReadFile("../mcphost/testdata/python-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return Object(v)
}
func TestExistingPythonLedgerAndPrivateFileChecks(t *testing.T) {
	fixture := pythonVectors(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(dir, "servers.yaml")
	control := filepath.Join(dir, "relay-control")
	if err := os.Mkdir(control, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := protectKey([]byte(Text(fixture["fernet_key"])))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "key"), key, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(control, "authorization.sqlite3")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE records(kind TEXT,id TEXT,payload BLOB,PRIMARY KEY(kind,id)); INSERT INTO records VALUES('meta','signing-key',?)", []byte(Text(fixture["encrypted_record"])))
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenLedger(t.Context(), registry)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Db.Close()
	seed, _ := base64.StdEncoding.DecodeString(Text(fixture["seed"]))
	if !Equal(s.Signer.Seed(), seed) {
		t.Fatal("changed Python signing key")
	}
	if runtime.GOOS == "windows" {
		return // Windows uses a DACL and DPAPI instead of POSIX mode bits.
	}
	if err := os.Chmod(filepath.Join(control, "key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLedger(t.Context(), registry); err == nil {
		t.Fatal("accepted public key-file permissions")
	}
}

func TestPythonSignaturesCanonicalNumbersAndUnicode(t *testing.T) {
	fixture := pythonVectors(t)
	seed, _ := base64.StdEncoding.DecodeString(Text(fixture["seed"]))
	key := ed25519.NewKeyFromSeed(seed)
	for _, item := range Array(fixture["vectors"]) {
		v := Object(item)
		body := Object(v["body"])
		b, err := Canonical(body)
		if err != nil || string(b) != v["canonical"] {
			t.Fatalf("Python canonical mismatch: %s (%v)", b, err)
		}
		proof, err := Sign(key, body)
		if err != nil {
			t.Fatal(err)
		}
		if !Equal(proof, v["proof"]) {
			t.Fatal("Go and Python signatures differ")
		}
		if _, err := Verify(Object(v["proof"]), PublicKey(key)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPythonFernetCompatibility(t *testing.T) {
	fixture := pythonVectors(t)
	key, _ := base64.URLEncoding.DecodeString(Text(fixture["fernet_key"]))
	plain, err := Unseal(key, []byte(Text(fixture["encrypted_record"])))
	if err != nil {
		t.Fatal(err)
	}
	v, err := Decode(plain)
	if err != nil || !Equal(v, fixture["record"]) {
		t.Fatal("Cannot read reference Python encrypted record")
	}
}
func TestStrictJSONRejectsDuplicateKeysTrailingDataAndDepth(t *testing.T) {
	for _, invalid := range []string{`{"x":1,"x":2}`, `{"x":{"a":1,"a":2}}`, `{} {}`, `{"x":NaN}`, `{"x":Infinity}`} {
		if _, err := Decode([]byte(invalid)); err == nil {
			t.Fatalf("Accepted ambiguous JSON: %s", invalid)
		}
	}
}

func TestFernetRejectsTamperedRecordsAndWrongKey(t *testing.T) {
	fixture := pythonVectors(t)
	key, _ := base64.URLEncoding.DecodeString(Text(fixture["fernet_key"]))
	token, err := Seal(key, []byte("private"))
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), token...)
	bad[len(bad)/2] ^= 1
	if _, err = Unseal(key, bad); err == nil {
		t.Fatal("accepted modified ciphertext")
	}
	wrong := append([]byte(nil), key...)
	wrong[0] ^= 1
	if _, err = Unseal(wrong, token); err == nil {
		t.Fatal("accepted wrong key")
	}
}
