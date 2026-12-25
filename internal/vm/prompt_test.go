// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestTerminalPrompterRejectsNonTTY(t *testing.T) {
	p := TerminalPrompter{
		In:           strings.NewReader(""),
		Out:          &bytes.Buffer{},
		IsTerminal:   func() bool { return false },
		ReadPassword: func() ([]byte, error) { return []byte("secret"), nil },
	}

	_, err := p.PromptAdd()
	if err == nil {
		t.Fatal("PromptAdd() error = nil, want non-TTY rejection")
	}
}

func TestTerminalPrompterPromptsMultipassWithDefaultPort(t *testing.T) {
	in := strings.NewReader(strings.Join([]string{
		"multipass",
		"vm-alpha",
		"10.0.0.10",
		"",
		"ubuntu",
		"existing-vm",
	}, "\n") + "\n")
	out := &bytes.Buffer{}
	p := TerminalPrompter{
		In:           in,
		Out:          out,
		IsTerminal:   func() bool { return true },
		ReadPassword: func() ([]byte, error) { return []byte("secret"), nil },
	}

	got, err := p.PromptAdd()
	if err != nil {
		t.Fatalf("PromptAdd() error = %v", err)
	}
	if got.Kind != KindMultipass {
		t.Fatalf("Kind = %q, want %q", got.Kind, KindMultipass)
	}
	if got.Port != 22 {
		t.Fatalf("Port = %d, want 22", got.Port)
	}
	if got.InstanceName != "existing-vm" {
		t.Fatalf("InstanceName = %q, want existing-vm", got.InstanceName)
	}
	if got.Password != "secret" {
		t.Fatalf("Password = %q, want secret", got.Password)
	}
	if got.OS != "ubuntu-24.04" {
		t.Fatalf("OS = %q, want ubuntu-24.04", got.OS)
	}
	if !strings.Contains(out.String(), "only provisions desktop access") {
		t.Fatalf("prompt output missing multipass services note: %q", out.String())
	}
	if !strings.Contains(out.String(), "Password: ") {
		t.Fatalf("prompt output missing password prompt: %q", out.String())
	}
}

func TestTerminalPrompterPromptsBYOVMWithoutInstanceName(t *testing.T) {
	in := strings.NewReader(strings.Join([]string{
		"byovm",
		"vm-bravo",
		"10.0.0.20",
		"2222",
		"ubuntu",
	}, "\n") + "\n")
	p := TerminalPrompter{
		In:           in,
		Out:          &bytes.Buffer{},
		IsTerminal:   func() bool { return true },
		ReadPassword: func() ([]byte, error) { return []byte("secret"), nil },
	}

	got, err := p.PromptAdd()
	if err != nil {
		t.Fatalf("PromptAdd() error = %v", err)
	}
	if got.Kind != KindBYOVM {
		t.Fatalf("Kind = %q, want %q", got.Kind, KindBYOVM)
	}
	if got.InstanceName != "" {
		t.Fatalf("InstanceName = %q, want empty", got.InstanceName)
	}
	if got.Port != 2222 {
		t.Fatalf("Port = %d, want 2222", got.Port)
	}
	if got.OS != "ubuntu-24.04" {
		t.Fatalf("OS = %q, want ubuntu-24.04", got.OS)
	}
}

func TestAddPromptSessionNormalizesNonPositivePort(t *testing.T) {
	for _, input := range []string{"0\n", "-1\n"} {
		session := addPromptSession{
			prompter: TerminalPrompter{Out: &bytes.Buffer{}},
			reader:   bufio.NewReader(strings.NewReader(input)),
		}
		port, err := session.readPort()
		if err != nil {
			t.Fatalf("readPort(%q) error = %v", input, err)
		}
		if port != defaultSSHPort {
			t.Fatalf("readPort(%q) = %d, want %d", input, port, defaultSSHPort)
		}
	}
}

func TestTerminalPrompterPromptAddDoesNotPromptForWindowsPythonPath(t *testing.T) {
	in := strings.NewReader(strings.Join([]string{
		"byovm",
		"win-host",
		"10.0.0.40",
		"22",
		"Administrator",
	}, "\n") + "\n")
	out := &bytes.Buffer{}
	p := TerminalPrompter{
		In:           in,
		Out:          out,
		IsTerminal:   func() bool { return true },
		ReadPassword: func() ([]byte, error) { return []byte("secret"), nil },
	}

	opts, err := p.PromptAdd()
	if err != nil {
		t.Fatalf("PromptAdd() error = %v", err)
	}
	if opts.Kind != KindBYOVM {
		t.Fatalf("Kind = %q, want %q", opts.Kind, KindBYOVM)
	}
	if opts.DisplayName != "win-host" {
		t.Fatalf("DisplayName = %q, want win-host", opts.DisplayName)
	}
	if gotOutput := out.String(); strings.Contains(gotOutput, "Windows Python path") {
		t.Fatalf("PromptAdd() output unexpectedly contains windows prompt: %q", gotOutput)
	}
}
