// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strconv"
	"strings"

	"ansy/oca/internal/tui/state"
	"ansy/oca/internal/tui/ui"
)

const defaultUbuntuOS = "ubuntu-24.04"

// newKindChooser is the first step of "add VM": pick whether the target is a
// Multipass VM we manage locally or a bring-your-own machine reached over SSH.
func newKindChooser() ui.SelectList {
	return ui.SelectList{
		Options: []ui.Option{
			{
				ID:     kindChoiceMultipass,
				Label:  "Multipass",
				Detail: "Local desktop sandbox",
			},
			{
				ID:     kindChoiceBYOVM,
				Label:  "BYO",
				Detail: "Bring-Your-Own machine",
			},
		},
		Width:    68,
		Height:   4,
		Wrap:     true,
		Selected: 0,
	}
}

// newMultipassChooser is the second step shown after picking the Multipass kind:
// create a fresh local VM or import an instance that already exists.
func newMultipassChooser() ui.SelectList {
	return ui.SelectList{
		Options: []ui.Option{
			{
				ID:     addChoiceCreateLocal,
				Label:  "Create new VM",
				Detail: "Launch a fresh local Multipass VM",
			},
			{
				ID:     addChoiceLocal,
				Label:  "Import existing VM",
				Detail: "Use an already-created Multipass instance",
			},
		},
		Width:    68,
		Height:   4,
		Wrap:     true,
		Selected: 0,
	}
}

func chooserView(title string, chooser ui.SelectList) string {
	var b strings.Builder
	b.WriteString(ui.PanelTitle(title))
	b.WriteString("\n")
	b.WriteString(chooser.View())
	return b.String()
}

func vmCreateFields() []ui.Field {
	return []ui.Field{
		{Label: "Name (optional)", Key: "name", Placeholder: "vm-auto"},
	}
}

func newAddRemoteForm() ui.Form {
	return ui.NewForm(
		"Add Remote SSH Machine",
		vmAddFields(),
	)
}

func vmAddFields() []ui.Field {
	return []ui.Field{
		{Label: "Name", Key: "name", Placeholder: "remote-lab-01", Required: true},
		{Label: "Host", Key: "host", Placeholder: "10.0.0.9", Required: true},
		{Label: "SSH port", Key: "port", Placeholder: "22", Initial: "22"},
		{Label: "User", Key: "user", Placeholder: "ubuntu", Initial: "ubuntu", Required: true},
		{Label: "Password", Key: "password", Placeholder: "ssh password", Required: true, Sensitive: true},
		{Label: "OS", Key: "os", Placeholder: defaultUbuntuOS, Initial: defaultUbuntuOS},
	}
}

func newAddLocalForm() ui.Form {
	return ui.NewForm(
		"Add Local Multipass VM",
		[]ui.Field{
			{Label: "Name", Key: "name", Placeholder: "vm-lab-01", Required: true},
			{Label: "Multipass instance", Key: "instance", Placeholder: "primary", Required: true},
			{Label: "SSH port", Key: "port", Placeholder: "22", Initial: "22"},
			{Label: "User", Key: "user", Placeholder: "ubuntu", Initial: "ubuntu", Required: true},
			{Label: "Password", Key: "password", Placeholder: "ssh password", Required: true, Sensitive: true},
			{Label: "OS", Key: "os", Placeholder: defaultUbuntuOS, Initial: defaultUbuntuOS},
		},
	)
}

func addRemoteRequestFromValues(vals map[string]string) state.VMAddRequest {
	return state.VMAddRequest{
		Kind:     "byovm",
		Name:     strings.TrimSpace(vals["name"]),
		Host:     strings.TrimSpace(vals["host"]),
		Port:     parsePort(vals["port"]),
		User:     strings.TrimSpace(vals["user"]),
		Password: vals["password"],
		OS:       strings.TrimSpace(vals["os"]),
	}
}

func addLocalRequestFromValues(vals map[string]string) state.VMAddRequest {
	return state.VMAddRequest{
		Kind:         "multipass",
		Name:         strings.TrimSpace(vals["name"]),
		Port:         parsePort(vals["port"]),
		User:         strings.TrimSpace(vals["user"]),
		Password:     vals["password"],
		OS:           strings.TrimSpace(vals["os"]),
		InstanceName: strings.TrimSpace(vals["instance"]),
	}
}

func parsePort(raw string) int {
	port := 22
	if raw = strings.TrimSpace(raw); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			port = parsed
		}
	}
	return port
}
