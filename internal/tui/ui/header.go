// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"strings"
)

// Header renders the top chrome of the TUI: two shared information rows, an
// optional tab strip, and a separator. The rows show:
//
//	row 1: NOCA CLI  v <version>                       router: <status> · gateway: <status>
//	row 2: target: <sandbox -> vm>                         task: <a> active · <q> queued
//	row 3 (advanced only): [1]Tasks  [2]Sandboxes  [3]VMs  [4]Inference  [5]Logs  [6]Settings
//
// A horizontal rule visually separates chrome from the body. Simple mode omits
// the tab strip (3 rows); advanced mode adds it (4 rows). The shared
// identity/workspace rows stay identical across modes so target context never
// moves.
type Header struct {
	Tabs    []string
	Active  int
	Context HeaderContext
}

// HeaderContext is the operator-visible state surfaced by the header.
// All fields are display-only strings populated by the app from the runtime
// snapshot; the header itself does no business logic beyond styling.
type HeaderContext struct {
	Version     string
	Router      string
	Gateway     string
	Sandbox     string
	Target      string
	VMLink      string
	ActiveTasks int
	Queued      int
}

// View composes the rendered header at the given width. The tab strip is only
// rendered when tabs are present (advanced mode), so simple mode keeps its two
// shared rows plus the rule.
func (h Header) View(width int) string {
	lines := []string{
		h.lineIdentity(width),
		h.lineWorkspace(width),
	}
	if len(h.Tabs) > 0 {
		lines = append(lines, h.lineTabs(width))
	}
	lines = append(lines, styles.Separator(width))
	return fitBlockWidth(strings.Join(lines, "\n"), width)
}

// lineIdentity keeps the product name anchored left and status clustered right.
func (h Header) lineIdentity(width int) string {
	brand := styles.Brand.Render("NOCA CLI")
	version := styles.Mute.Render(fmt.Sprintf("v %s", orDefaultStr(h.Context.Version, "dev")))
	router := healthChip("router", h.Context.Router)
	gateway := healthChip("gateway", h.Context.Gateway)
	return joinLine(" "+brand+"  "+version, statusCluster(router, gateway), width)
}

// lineWorkspace is mode-independent: simple and advanced views share the same
// target/task strip so operators can find target state in one fixed place.
func (h Header) lineWorkspace(width int) string {
	target := styles.Mute.Render("target: " + orDefaultStr(h.Context.Target, "none"))
	tasks := styles.Mute.Render(fmt.Sprintf("task: %d active · %d queued", h.Context.ActiveTasks, h.Context.Queued))
	left := " " + target
	right := statusCluster(tasks)
	return joinLine(left, right, width)
}

// lineTabs renders the advanced-mode tab strip on its own row, just above the
// separator so navigation sits adjacent to the body it switches.
func (h Header) lineTabs(width int) string {
	return joinLine(" "+h.tabStrip(), "", width)
}

func (h Header) tabStrip() string {
	pieces := make([]string, 0, len(h.Tabs))
	for i, label := range h.Tabs {
		if i == h.Active {
			pieces = append(pieces, styles.TabActive.Render(fmt.Sprintf("[%d]%s", i+1, label)))
		} else {
			mnemonic := styles.TabMnemonic.Render(fmt.Sprintf("[%d]", i+1))
			pieces = append(pieces, styles.TabInactive.Render(mnemonic+label))
		}
	}
	return strings.Join(pieces, "  ")
}

func statusCluster(parts ...string) string {
	return " " + strings.Join(parts, "  ·  ") + " "
}

// healthChip styles a "<label>: <status>" pair, deriving the status style from
// Classify so severity is recognised by exact match rather than substring.
func healthChip(label, status string) string {
	text := strings.TrimSpace(status)
	if text == "" {
		text = "unknown"
	}
	return styles.Mute.Render(label+": ") + Classify(text).Style().Render(text)
}

func orDefaultStr(value, def string) string {
	if s := strings.TrimSpace(value); s != "" {
		return s
	}
	return def
}
