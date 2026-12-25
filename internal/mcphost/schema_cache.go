// SPDX-License-Identifier: Apache-2.0

package mcphost

import (
	"crypto/sha256"
	"sync"

	"ansy/oca/internal/relay"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const schemaCacheEntries = 128
const schemaCacheMaxInput = 64 * 1024

// Compiled schemas are immutable and validation owns its per-call state. Cache
// only validators, never validation results or authorization decisions. Large
// schemas remain supported but are not retained in the process-wide cache.
type schemaCache struct {
	mu      sync.Mutex
	entries map[[32]byte]*jsonschema.Schema
	order   [][32]byte
}

var toolSchemas schemaCache

func compileSchema(v any) (*jsonschema.Schema, error) { return toolSchemas.compile(v) }

func (c *schemaCache) compile(v any) (*jsonschema.Schema, error) {
	raw, err := relay.Canonical(v)
	if err != nil {
		return nil, relay.Failure("relay_schema_unsupported")
	}
	if len(raw) > schemaCacheMaxInput {
		return compileSchemaUncached(v)
	}
	key := sha256.Sum256(raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.entries[key]; s != nil {
		return s, nil
	}
	// Own the schema input: a caller changing its map must not change an already
	// cached validator. The key includes the entire schema, including definitions.
	snapshot, err := relay.Decode(raw)
	if err != nil {
		return nil, relay.Failure("relay_schema_unsupported")
	}
	s, err := compileSchemaUncached(snapshot)
	if err != nil {
		return nil, err
	}
	if c.entries == nil {
		c.entries = make(map[[32]byte]*jsonschema.Schema)
	}
	if len(c.order) == schemaCacheEntries {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
	c.entries[key] = s
	c.order = append(c.order, key)
	return s, nil
}
