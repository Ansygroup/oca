// SPDX-License-Identifier: Apache-2.0
package mcphost

import (
	"fmt"
	"ansy/oca/internal/relay"
	"strings"
	"sync"
	"testing"
)

func TestSchemaCacheReusesContentAndSeparatesChanges(t *testing.T) {
	var cache schemaCache
	input := value{"type": "integer", "minimum": 1}
	first, err := cache.compile(input)
	if err != nil {
		t.Fatal(err)
	}
	same, err := cache.compile(value{"minimum": 1, "type": "integer"})
	if err != nil || first != same {
		t.Fatalf("identical schema not reused: %v", err)
	}
	input["minimum"] = 10
	changed, err := cache.compile(input)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first || changed.Validate(5) == nil || first.Validate(5) != nil {
		t.Fatal("schema change altered or reused old validator")
	}
	if first.Validate("5") == nil {
		t.Fatal("cache bypassed argument validation")
	}
}

func TestSchemaCacheBoundAndUnsupportedSchemas(t *testing.T) {
	var cache schemaCache
	for i := 0; i < schemaCacheEntries+20; i++ {
		if _, err := cache.compile(value{"type": "integer", "description": fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(cache.entries) != schemaCacheEntries {
		t.Fatalf("cache size: %d", len(cache.entries))
	}
	before := len(cache.entries)
	if _, err := cache.compile(value{"type": "string", "description": strings.Repeat("x", schemaCacheMaxInput)}); err != nil {
		t.Fatal(err)
	}
	if len(cache.entries) != before {
		t.Fatal("large schema was cached")
	}
	if _, err := cache.compile(value{"$ref": "https://example.invalid/schema"}); err == nil {
		t.Fatal("external reference accepted")
	}
}

func TestSchemaCacheConcurrentValidation(t *testing.T) {
	var cache schemaCache
	var group sync.WaitGroup
	for i := 0; i < 32; i++ {
		group.Go(func() {
			schema, err := cache.compile(value{"type": "object", "properties": value{"n": value{"type": "integer"}}, "required": []any{"n"}})
			if err != nil {
				t.Error(err)
				return
			}
			if schema.Validate(value{"n": 1}) != nil || schema.Validate(value{"n": "invalid"}) == nil {
				t.Error("incorrect concurrent validation")
			}
		})
	}
	group.Wait()
	if len(cache.entries) != 1 {
		t.Fatalf("entries: %d", len(cache.entries))
	}
}

func TestChangedCatalogCannotReuseOldApprovalSchema(t *testing.T) {
	f := setupHost(t)
	prepareApprovedCall(t, f)
	f.transaction(t, func(tx *relay.LedgerTx) (value, error) {
		schema := value{"type": "object", "properties": value{"a": value{"type": "integer", "maximum": 10}}, "required": []any{"a"}}
		return nil, catalog(tx, f.scope, "math", []any{value{"name": "add", "inputSchema": schema}}, nil)
	})
	_, err := f.ledger.Transaction(t.Context(), func(tx *relay.LedgerTx) (value, error) {
		_, err := authorize(tx, f.scopeID, f.scope, "math", callMessage(value{"a": 42}))
		return nil, err
	})
	if relay.ErrorCode(err) != "mcp_relay_arguments_invalid" {
		t.Fatalf("stale schema accepted after catalog change: %v", err)
	}
}
