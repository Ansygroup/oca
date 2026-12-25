// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxcfg

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"

	"ansy/oca/internal/inferenceendpoint"
	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// RewriteManagedInferenceURLs repairs only router-host URLs in known client
// sections. Intentional direct provider URLs and unrelated TOML remain intact.
func RewriteManagedInferenceURLs(data []byte) ([]byte, error) {
	var config map[string]any
	if err := toml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("invalid inference TOML configuration")
	}
	var parser unstable.Parser
	parser.Reset(data)
	var section []string
	var edits []profileEdit
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			section, _, _ = profileNodeKeys(node)
		case unstable.KeyValue:
			collectInferenceURLEdits(node, section, &edits)
		}
	}
	if parser.Error() != nil {
		return nil, fmt.Errorf("cannot locate inference URL fields")
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	result := append([]byte(nil), data...)
	for _, e := range edits {
		result = append(append(append([]byte(nil), result[:e.start]...), e.text...), result[e.end:]...)
	}
	return result, nil
}

func collectInferenceURLEdits(node *unstable.Node, parent []string, edits *[]profileEdit) {
	names, _, _ := profileNodeKeys(node)
	path := append(append([]string(nil), parent...), names...)
	value := node.Value()
	if value.Kind == unstable.InlineTable {
		children := value.Children()
		for children.Next() {
			collectInferenceURLEdits(children.Node(), path, edits)
		}
		return
	}
	desired := managedClientURL(path)
	if desired == "" || value.Kind != unstable.String || string(value.Data) == desired {
		return
	}
	u, err := url.Parse(string(value.Data))
	if err != nil || u.Hostname() != inferenceendpoint.Host {
		return
	}
	start := int(value.Raw.Offset)
	*edits = append(*edits, profileEdit{start, start + int(value.Raw.Length), strconv.Quote(desired)})
}

func managedClientURL(path []string) string {
	if len(path) < 2 || path[len(path)-1] != "base_url" {
		return ""
	}
	switch path[0] {
	case "parser":
		if len(path) == 2 {
			return inferenceendpoint.BaseURL + "/completions"
		}
	case "models", "model_providers":
		if len(path) == 3 {
			return inferenceendpoint.BaseURL
		}
	}
	return ""
}

// ReconcileInferenceURLs surfaces any failed repair; a successful router curl
// alone cannot establish that the agent's configured endpoint is usable.
func ReconcileInferenceURLs(ctx context.Context, runtime CommandRunner, target string, codex bool) error {
	paths := []string{ConfigPath}
	if codex {
		paths = append(paths, "/app/.codex/config.toml")
	}
	for _, path := range paths {
		result, err := runtime.Run(ctx, "sandbox", "exec", "-n", target, "--no-tty", "--timeout", "10", "--", "cat", path)
		if err != nil {
			return fmt.Errorf("read inference configuration %s: %w", path, err)
		}
		before := []byte(result.Stdout)
		after, err := RewriteManagedInferenceURLs(before)
		if err != nil {
			return err
		}
		if string(before) == string(after) {
			continue
		}
		if err := replaceSandboxConfig(ctx, runtime, target, path, before, after); err != nil {
			return fmt.Errorf("repair inference configuration %s: %w", path, err)
		}
	}
	return nil
}
