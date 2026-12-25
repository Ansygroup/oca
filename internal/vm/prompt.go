// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type TerminalPrompter struct {
	In           io.Reader
	Out          io.Writer
	IsTerminal   func() bool
	ReadPassword func() ([]byte, error)
}

func (p TerminalPrompter) PromptAdd() (AddOptions, error) {
	if err := p.validate(); err != nil {
		return AddOptions{}, err
	}
	session := addPromptSession{prompter: p, reader: bufio.NewReader(p.In)}
	kind, err := session.readKind()
	if err != nil {
		return AddOptions{}, err
	}
	if kind == KindMultipass {
		if _, err := fmt.Fprintln(p.Out, "Note: vm add kind multipass only provisions desktop access; use kind byovm to deploy NOCA services."); err != nil {
			return AddOptions{}, err
		}
	}
	displayName, err := session.ask("Display name")
	if err != nil {
		return AddOptions{}, err
	}
	address, err := session.ask("Host or IP")
	if err != nil {
		return AddOptions{}, err
	}
	port, err := session.readPort()
	if err != nil {
		return AddOptions{}, err
	}
	username, err := session.ask("SSH username")
	if err != nil {
		return AddOptions{}, err
	}
	password, err := session.readPassword()
	if err != nil {
		return AddOptions{}, err
	}
	instanceName, err := session.readInstanceName(kind)
	if err != nil {
		return AddOptions{}, err
	}
	return AddOptions{
		Kind:         kind,
		DisplayName:  displayName,
		Address:      address,
		Port:         port,
		Username:     username,
		Password:     password,
		OS:           "ubuntu-24.04",
		InstanceName: instanceName,
	}, nil
}

type addPromptSession struct {
	prompter TerminalPrompter
	reader   *bufio.Reader
}

func (p TerminalPrompter) validate() error {
	if p.IsTerminal != nil && !p.IsTerminal() {
		return fmt.Errorf("vm add requires an interactive terminal")
	}
	if p.In == nil {
		return fmt.Errorf("prompt input is required")
	}
	if p.Out == nil {
		return fmt.Errorf("prompt output is required")
	}
	if p.ReadPassword == nil {
		return fmt.Errorf("password reader is required")
	}
	return nil
}

func (s addPromptSession) ask(label string) (string, error) {
	if _, err := fmt.Fprintf(s.prompter.Out, "%s: ", label); err != nil {
		return "", err
	}
	line, err := s.reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (s addPromptSession) readKind() (Kind, error) {
	raw, err := s.ask("Kind (multipass|byovm)")
	if err != nil {
		return "", err
	}
	kind := Kind(strings.ToLower(raw))
	if kind != KindMultipass && kind != KindBYOVM {
		return "", fmt.Errorf("invalid vm kind %q", raw)
	}
	return kind, nil
}

func (s addPromptSession) readPort() (int, error) {
	raw, err := s.ask("SSH port")
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(raw) == "" {
		return 22, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("parse ssh port: %w", err)
	}
	if port <= 0 {
		return defaultSSHPort, nil
	}
	return port, nil
}

func (s addPromptSession) readPassword() (string, error) {
	if _, err := fmt.Fprint(s.prompter.Out, "Password: "); err != nil {
		return "", err
	}
	password, err := s.prompter.ReadPassword()
	return strings.TrimSpace(string(password)), err
}

func (s addPromptSession) readInstanceName(kind Kind) (string, error) {
	if kind != KindMultipass {
		return "", nil
	}
	return s.ask("Multipass instance name")
}
