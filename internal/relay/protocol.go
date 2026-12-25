// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package mcphost owns host MCP transports, credentials and authorization.
package relay

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

const Version = 2
const MaxFrame = 16 * 1024 * 1024

type value = map[string]any

// Error contains a fixed diagnostic code and an optional environment variable
// name, never upstream diagnostics or credential values.
type Error struct {
	Code     string
	Variable string
}

func (e *Error) Error() string {
	if e.Code == "mcp_relay_listener_permission_denied" {
		return "MCP host: " + e.Code + ": sandbox relay listener was denied permission; check OpenShell compatibility with the protected agent runtime and relay directory permissions"
	}
	return "MCP host: " + e.Code
}
func Failure(code string) error { return &Error{Code: "mcp_" + code} }
func Object(v any) value        { m, _ := v.(map[string]any); return m }
func Text(v any) string         { s, _ := v.(string); return s }
func Array(v any) []any {
	switch a := v.(type) {
	case []any:
		return a
	case []string:
		result := make([]any, len(a))
		for i, s := range a {
			result[i] = s
		}
		return result
	default:
		return nil
	}
}
func Number(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}
func CopyValue(v value) value {
	c := value{}
	for k, x := range v {
		c[k] = x
	}
	return c
}
func Identifier() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// decode rejects duplicate members, trailing JSON and non-finite numbers.
func Decode(data []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	v, err := decodeValue(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, Failure("relay_access_denied")
	}
	return v, nil
}

func decodeValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, Failure("relay_frame_too_large")
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		return decodeObject(d, depth+1)
	case json.Delim('['):
		a := []any{}
		for d.More() {
			v, e := decodeValue(d, depth+1)
			if e != nil {
				return nil, e
			}
			a = append(a, v)
		}
		_, err = d.Token()
		return a, err
	default:
		return t, nil
	}
}

func decodeObject(d *json.Decoder, depth int) (any, error) {
	m := value{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		k, ok := t.(string)
		if !ok {
			return nil, Failure("relay_access_denied")
		}
		if _, exists := m[k]; exists {
			return nil, Failure("relay_access_denied")
		}
		v, err := decodeValue(d, depth)
		if err != nil {
			return nil, err
		}
		m[k] = v
	}
	_, err := d.Token()
	return m, err
}

// canonical matches Python json.dumps(sort_keys=True, ensure_ascii=False).
// In particular, Python float spelling is part of the signed wire protocol.
func Canonical(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := writeCanonical(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeCanonical(b *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case map[string]any:
		return writeObject(b, x)
	case []any:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, item); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case string:
		writeString(b, x)
	case json.Number:
		return writeNumber(b, x)
	case float64:
		return writeFloat(b, x)
	default:
		return writeTyped(b, v)
	}
	return nil
}

func writeObject(b *bytes.Buffer, m value) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		writeString(b, k)
		b.WriteByte(':')
		if err := writeCanonical(b, m[k]); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

func writeString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 32 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

func writeNumber(b *bytes.Buffer, n json.Number) error {
	if !strings.ContainsAny(string(n), ".eE") {
		b.WriteString(string(n))
		return nil
	}
	f, err := n.Float64()
	if err != nil {
		return err
	}
	return writeFloat(b, f)
}

func writeFloat(b *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return Failure("relay_access_denied")
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	parts := strings.Split(s, "e")
	exp, _ := strconv.Atoi(parts[1])
	if exp >= -4 && exp < 16 {
		s = strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
	} else {
		s = fmt.Sprintf("%se%+03d", parts[0], exp)
	}
	b.WriteString(s)
	return nil
}

func Digest(v any) string {
	b, err := Canonical(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func Equal(a, b any) bool {
	aa, e1 := Canonical(a)
	bb, e2 := Canonical(b)
	return e1 == nil && e2 == nil && bytes.Equal(aa, bb)
}
func PublicKey(k ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
}
func Sign(k ed25519.PrivateKey, body value) (value, error) {
	b, err := Canonical(body)
	if err != nil {
		return nil, err
	}
	return value{"body": body, "signature": base64.StdEncoding.EncodeToString(ed25519.Sign(k, b))}, nil
}
func Verify(proof value, key string) (value, error) {
	pk, e1 := base64.StdEncoding.Strict().DecodeString(key)
	signature, e2 := base64.StdEncoding.Strict().DecodeString(Text(proof["signature"]))
	body := Object(proof["body"])
	b, err := Canonical(body)
	if len(proof) != 2 || body == nil || e1 != nil || e2 != nil || len(pk) != 32 || err != nil || !ed25519.Verify(pk, b, signature) {
		return nil, Failure("relay_access_denied")
	}
	return body, nil
}

func Integer(v any) bool {
	switch n := v.(type) {
	case json.Number:
		_, err := n.Int64()
		return err == nil
	case int, int64:
		return true
	case float64:
		return !math.IsNaN(n) && !math.IsInf(n, 0) && math.Trunc(n) == n && math.Abs(n) <= 1<<53
	default:
		return false
	}
}
func ReplaceQuote(s string) string { return strings.ReplaceAll(s, "'", "'\"'\"'") }

func writeTyped(b *bytes.Buffer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// Typed slices and structs must use the same sorted object encoding as
	// their decoded JSON representation. Otherwise a valid response cannot
	// be verified by a peer that has decoded it into ordinary JSON values.
	if len(data) > 0 && (data[0] == '[' || data[0] == '{') {
		var decoded any
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&decoded); err != nil {
			return err
		}
		return writeCanonical(b, decoded)
	}
	b.Write(data)
	return nil
}
