// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package logview

import "strings"

// FilterContainerLines returns container lines containing query, case-insensitively.
func FilterContainerLines(lines []string, query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		if lines == nil {
			return nil
		}
		return append(make([]string, 0, len(lines)), lines...)
	}

	needle := strings.ToLower(query)
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.Contains(strings.ToLower(line), needle) {
			filtered = append(filtered, line)
		}
	}
	return filtered
}

// FilterExecutionEvents returns execution events matching visible fields, case-insensitively.
func FilterExecutionEvents(events []ExecutionEvent, query string) []ExecutionEvent {
	query = strings.TrimSpace(query)
	if query == "" {
		if events == nil {
			return nil
		}
		return append(make([]ExecutionEvent, 0, len(events)), events...)
	}

	needle := strings.ToLower(query)
	filtered := make([]ExecutionEvent, 0, len(events))
	for _, event := range events {
		if strings.Contains(strings.ToLower(FormatExecutionEventRow(event)), needle) {
			filtered = append(filtered, event)
		}
	}
	return filtered
}
