// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type state struct {
	Image   bool   `json:"image"`
	Present bool   `json:"present"`
	Running bool   `json:"running"`
	Name    string `json:"name"`
	Label   string `json:"label"`
	Tag     string `json:"tag"`
	PID     int    `json:"pid"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing Docker command")
	}
	path := os.Getenv("FAKE_DOCKER_STATE")
	if path == "" {
		return fmt.Errorf("FAKE_DOCKER_STATE is required")
	}
	if trace := os.Getenv("FAKE_DOCKER_TRACE"); trace != "" {
		file, err := os.OpenFile(trace, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(file, strings.Join(args, " "))
		_ = file.Close()
	}
	current, err := readState(path)
	if err != nil {
		return err
	}
	switch args[0] {
	case "info":
		fmt.Println(`"fake-docker"`)
	case "build":
		current.Image = true
		return writeState(path, current)
	case "image":
		if !current.Image {
			return fmt.Errorf("no such image")
		}
		fmt.Println("fake-image")
	case "container":
		return containerCommand(path, current, args[1:])
	case "run":
		return startContainer(path, current, args[1:])
	default:
		return fmt.Errorf("unexpected Docker command %q", args[0])
	}
	return nil
}

func readState(path string) (state, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return state{}, nil
	}
	if err != nil {
		return state{}, err
	}
	var current state
	return current, json.Unmarshal(data, &current)
}

func writeState(path string, current state) error {
	data, err := json.Marshal(current)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func containerCommand(path string, current state, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing container subcommand")
	}
	switch args[0] {
	case "ls":
		if current.Present {
			fmt.Println("fake-container-id")
		}
	case "inspect":
		if !current.Present {
			return fmt.Errorf("no such container")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"Name":   "/" + current.Name,
			"Config": map[string]any{"Image": current.Tag, "Labels": map[string]string{"com.noca.component": current.Label}},
			"State":  map[string]bool{"Running": current.Running},
		})
	case "stop":
		if !current.Present || !current.Running {
			return fmt.Errorf("container is not running")
		}
		process, err := os.FindProcess(current.PID)
		if err != nil {
			return err
		}
		_ = process.Signal(syscall.SIGTERM)
		current.Running = false
		return writeState(path, current)
	case "rm":
		if current.Running {
			return fmt.Errorf("container is running")
		}
		current.Present = false
		return writeState(path, current)
	default:
		return fmt.Errorf("unexpected container subcommand %q", args[0])
	}
	return nil
}

func startContainer(path string, current state, args []string) error {
	if current.Present {
		return fmt.Errorf("container already exists")
	}
	if os.Getenv("NVIDIA_API_KEY") == "" {
		return fmt.Errorf("API key missing from Docker client environment")
	}
	port, err := parseContainerArgs(&current, args)
	if err != nil {
		return err
	}
	server := os.Getenv("FAKE_GUARDRAIL_SERVER")
	if server == "" {
		return fmt.Errorf("fake server executable is required")
	}
	command := exec.Command(server, "server", "--port", port)
	logFile, err := os.OpenFile(filepath.Join(filepath.Dir(path), "fake-server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = logFile.Close() }()
	command.Stdout, command.Stderr = logFile, logFile
	if err := command.Start(); err != nil {
		return err
	}
	current.PID = command.Process.Pid
	current.Present, current.Running = true, true
	if err := writeState(path, current); err != nil {
		_ = command.Process.Kill()
		return err
	}
	_ = command.Process.Release()
	fmt.Println("fake-container-id")
	return nil
}

func parseContainerArgs(current *state, args []string) (string, error) {
	var port string
	for index := 0; index < len(args); index++ {
		option := args[index]
		if option == "noca/guardrails:0.24.1-py3.12" {
			current.Tag = option
		}
		if option != "--name" && option != "--label" && option != "--publish" && option != "--mount" && option != "--env" {
			continue
		}
		if index+1 >= len(args) {
			return "", fmt.Errorf("missing %s value", option)
		}
		if err := applyContainerOption(current, &port, option, args[index+1]); err != nil {
			return "", err
		}
		index++
	}
	if current.Name == "" || current.Tag == "" || port == "" {
		return "", fmt.Errorf("incomplete container arguments")
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", err
	}
	return port, nil
}

func applyContainerOption(current *state, port *string, option, value string) error {
	switch option {
	case "--name":
		current.Name = value
	case "--label":
		current.Label = strings.TrimPrefix(value, "com.noca.component=")
	case "--publish":
		parts := strings.Split(value, ":")
		if len(parts) != 3 || parts[0] != "127.0.0.1" {
			return fmt.Errorf("unexpected port binding %q", value)
		}
		*port = parts[1]
	}
	return nil
}
