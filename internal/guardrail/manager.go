// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guardrail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	guardrailassets "ansy/oca/examples/guardrails"
	"ansy/oca/internal/credentials"
	"ansy/oca/internal/systemcmd"
)

var dockerExecutablePath = systemcmd.DockerPath
var hostUserIDs = func() (int, int) { return os.Getuid(), os.Getgid() }
var credentialStorageEnabled = credentials.Enabled

var ErrCredentialMigrationRequired = errors.New("guardrail credential migration required: run noca credentials migrate")

// SetCredentialStorageForTesting selects the explicit legacy adapter for tests
// that exercise existing file and fake-Docker behavior on every host platform.
func SetCredentialStorageForTesting(enabled bool) func() {
	previous := credentialStorageEnabled
	credentialStorageEnabled = func(string) bool { return enabled }
	return func() { credentialStorageEnabled = previous }
}

// SetDockerPathForTesting replaces Docker resolution for tests and returns a
// function that restores the production resolver. Tests must not call it in parallel.
func SetDockerPathForTesting(path string) func() {
	previous := dockerExecutablePath
	dockerExecutablePath = func() (string, error) { return path, nil }
	return func() { dockerExecutablePath = previous }
}

// SetHostUserIDsForTesting supplies a host identity for fake-Docker tests.
// Tests must not call it in parallel.
func SetHostUserIDsForTesting(uid, gid int) func() {
	previous := hostUserIDs
	hostUserIDs = func() (int, int) { return uid, gid }
	return func() { hostUserIDs = previous }
}

type Manager struct {
	Root    string
	Secrets *credentials.Store
}

func (m Manager) credentialStore() *credentials.Store {
	if m.Secrets != nil {
		return m.Secrets
	}
	return &credentials.Store{Root: filepath.Dir(m.Root)}
}

const (
	imageName       = "noca/guardrails:0.24.1-py3.12"
	containerName   = "noca-guardrail"
	containerLabel  = "com.noca.component=guardrails"
	containerPolicy = "/opt/noca/guardrails/policy"
	containerPort   = "8000"
)

type Status struct {
	Configured  bool   `json:"configured"`
	Installed   bool   `json:"installed"`
	Running     bool   `json:"running"`
	Container   string `json:"container,omitempty"`
	Model       string `json:"model,omitempty"`
	Endpoint    string `json:"endpoint,omitempty"`
	URL         string `json:"url,omitempty"`
	LogsCommand string `json:"logs_command,omitempty"`
}

func (m Manager) configPath() string { return filepath.Join(m.Root, "config.yaml") }
func (m Manager) keyPath() string    { return filepath.Join(m.Root, "api-key") }
func (m Manager) policyPath() string { return filepath.Join(m.Root, "policy") }
func (m Manager) buildPath() string  { return filepath.Join(m.Root, "build") }

// Setup builds the pinned Python 3.12 image and installs the bundled policy.
// Existing configuration and edited policy files are never overwritten.
func (m Manager) Setup(ctx context.Context, python string, out, errOut io.Writer) error {
	if python != "" && filepath.Base(python) != "python3.12" {
		return fmt.Errorf("managed Guardrails runs Python 3.12 in Docker; remove --python %q", python)
	}
	if err := dockerReady(ctx); err != nil {
		return fmt.Errorf("docker is required for Guardrails setup: %w", err)
	}
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return fmt.Errorf("create guardrail directory: %w", err)
	}
	if err := os.Chmod(m.Root, 0o700); err != nil {
		return fmt.Errorf("secure guardrail directory: %w", err)
	}
	if err := m.installPolicy(); err != nil {
		return err
	}
	if err := m.ensureDefaultConfig(); err != nil {
		return err
	}
	dockerfile, err := guardrailassets.Files.ReadFile("Dockerfile")
	if err != nil {
		return fmt.Errorf("read embedded Guardrails Dockerfile: %w", err)
	}
	if err := writePrivateFile(filepath.Join(m.buildPath(), "Dockerfile"), dockerfile); err != nil {
		return fmt.Errorf("prepare Guardrails Docker build: %w", err)
	}
	dockerPath, err := dockerExecutablePath()
	if err != nil {
		return err
	}
	if err := runCommand(ctx, out, errOut, dockerPath, "build", "--pull", "-t", imageName, m.buildPath()); err != nil {
		return fmt.Errorf("build Guardrails image: %w", err)
	}
	return nil
}

func (m Manager) ensureDefaultConfig() error {
	if _, err := os.Stat(m.configPath()); errors.Is(err, os.ErrNotExist) {
		return Save(m.configPath(), DefaultConfig())
	} else if err != nil {
		return err
	}
	return nil
}

func runCommand(ctx context.Context, out, errOut io.Writer, path string, args ...string) error {
	command := exec.CommandContext(ctx, path, args...)
	command.Stdout, command.Stderr = out, errOut
	return command.Run()
}

func (m Manager) installPolicy() error {
	for _, name := range []string{"config.yml", "prompts.yml"} {
		destination := filepath.Join(m.policyPath(), ConfigID, name)
		if _, err := os.Stat(destination); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		data, err := guardrailassets.Files.ReadFile(path.Join(ConfigID, name))
		if err != nil {
			return err
		}
		if err := writePrivateFile(destination, data); err != nil {
			return fmt.Errorf("install Guardrails policy: %w", err)
		}
	}
	return nil
}

// SaveKey persists a key supplied on stdin without exposing it in shell arguments.
func (m Manager) SaveKey(ctx context.Context, reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, 8193))
	if err != nil {
		return "", errors.New("read API key failed")
	}
	key := strings.TrimSpace(string(data))
	if key == "" || len(data) > 8192 || strings.ContainsAny(key, "\r\n") {
		return "", errors.New("API key must be a nonempty single line of at most 8192 bytes")
	}
	if credentialStorageEnabled(filepath.Dir(m.Root)) {
		if err := m.requireLegacyKeyMigration(); err != nil {
			return "", err
		}
		ref, err := m.credentialStore().Create(ctx, "guardrail", "api-key", []byte(key))
		if err != nil {
			return "", err
		}
		return ref, credentials.WritePrivate(filepath.Join(m.Root, "api-key-ref"), []byte(ref))
	}
	return "", writePrivateFile(m.keyPath(), []byte(key))
}

// Migration commits the store-backed configuration before removing the old key.
// SaveKey cannot safely remove it because its caller has not saved that config.
func (m Manager) requireLegacyKeyMigration() error {
	_, err := os.Lstat(m.keyPath())
	if err == nil {
		return ErrCredentialMigrationRequired
	}
	if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m Manager) apiKey(ctx context.Context, cfg Config) (string, error) {
	if cfg.CredentialSource == "store" {
		raw, err := m.credentialStore().Read(ctx, cfg.CredentialRef)
		return string(raw), err
	}
	if cfg.CredentialSource != "file" {
		if key := strings.TrimSpace(os.Getenv(cfg.APIKeyEnv)); key != "" {
			return key, nil
		}
		return "", fmt.Errorf("API key unavailable: set %s or use guardrail configure --api-key-stdin", cfg.APIKeyEnv)
	}
	if credentialStorageEnabled(filepath.Dir(m.Root)) {
		return "", ErrCredentialMigrationRequired
	}
	data, err := os.ReadFile(m.keyPath())
	if err != nil {
		return "", errors.New("stored Guardrails API key unavailable; use guardrail configure --api-key-stdin")
	}
	if key := strings.TrimSpace(string(data)); key != "" {
		return key, nil
	}
	return "", errors.New("stored Guardrails API key is empty")
}

func (m Manager) Status(ctx context.Context) (Status, error) {
	status := Status{LogsCommand: "docker logs " + containerName}
	status.Installed = imageAvailable(ctx)
	container, err := inspectContainer(ctx)
	if err != nil {
		return status, err
	}
	if container != nil {
		status.Container = containerName
	}
	cfg, err := Load(m.configPath())
	if errors.Is(err, os.ErrNotExist) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	status.Configured, status.Model, status.Endpoint, status.URL = true, cfg.Model, cfg.Endpoint, serviceURL(cfg)
	status.Running = container != nil && container.owned() && container.State.Running && m.configServed(ctx, cfg)
	return status, nil
}

// Verify confirms that the managed server is running and can complete an input check.
func (m Manager) Verify(ctx context.Context) (Config, error) {
	cfg, err := Load(m.configPath())
	if err != nil {
		return Config{}, fmt.Errorf("load Guardrails config: %w", err)
	}
	container, err := inspectContainer(ctx)
	if err != nil {
		return Config{}, err
	}
	if container == nil || !container.owned() || !container.State.Running || !m.configServed(ctx, cfg) {
		return Config{}, errors.New("guardrails is not running; run guardrail start first")
	}
	if err := m.verifyCheck(ctx, cfg); err != nil {
		return Config{}, fmt.Errorf("guardrails input check failed: %w", err)
	}
	return cfg, nil
}

func serviceURL(cfg Config) string { return "http://127.0.0.1:" + strconv.Itoa(cfg.Port) }

// HasActiveServer reports a running managed container even if its HTTP check fails.
func (m Manager) HasActiveServer(ctx context.Context) (bool, error) {
	container, err := inspectContainer(ctx)
	if err != nil {
		return false, err
	}
	return container != nil && container.owned() && container.State.Running, nil
}

type dockerContainer struct {
	Name   string `json:"Name"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Running bool `json:"Running"`
	} `json:"State"`
}

func (c dockerContainer) owned() bool {
	return c.Name == "/"+containerName && c.Config.Image == imageName && c.Config.Labels["com.noca.component"] == "guardrails"
}

func dockerOutput(ctx context.Context, extraEnv []string, args ...string) ([]byte, error) {
	dockerPath, err := dockerExecutablePath()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, dockerPath, args...)
	if len(extraEnv) > 0 {
		command.Env = append(os.Environ(), extraEnv...)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()+" "+string(output)))
	}
	return output, nil
}

func dockerReady(ctx context.Context) error {
	output, err := dockerOutput(ctx, nil, "info", "--format", "{{json .ServerVersion}}")
	if err != nil {
		return err
	}
	var version string
	if err := json.Unmarshal(bytes.TrimSpace(output), &version); err != nil || version == "" {
		return fmt.Errorf("docker daemon did not report a server version: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

func imageAvailable(ctx context.Context) bool {
	_, err := dockerOutput(ctx, nil, "image", "inspect", imageName, "--format", "{{.Id}}")
	return err == nil
}

func inspectContainer(ctx context.Context) (*dockerContainer, error) {
	output, err := dockerOutput(ctx, nil, "container", "ls", "-a", "--filter", "name=^/"+containerName+"$", "--format", "{{.ID}}")
	if err != nil {
		return nil, fmt.Errorf("list Guardrails containers: %w", err)
	}
	id := strings.TrimSpace(string(output))
	if id == "" {
		return nil, nil
	}
	output, err = dockerOutput(ctx, nil, "container", "inspect", id, "--format", "{{json .}}")
	if err != nil {
		return nil, fmt.Errorf("inspect Guardrails container: %w", err)
	}
	var container dockerContainer
	if err := json.Unmarshal(output, &container); err != nil {
		return nil, fmt.Errorf("decode Guardrails container details: %w", err)
	}
	return &container, nil
}

func (m Manager) configServed(ctx context.Context, cfg Config) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, serviceURL(cfg)+"/v1/rails/configs", nil)
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: time.Second}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return false
	}
	var configs []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&configs); err != nil {
		return false
	}
	for _, item := range configs {
		if item.ID == ConfigID {
			return true
		}
	}
	return false
}

func (m Manager) Start(ctx context.Context) (bool, error) {
	cfg, err := Load(m.configPath())
	if err != nil {
		return false, fmt.Errorf("load Guardrails config; run setup first: %w", err)
	}
	uid, gid := hostUserIDs()
	if uid == 0 {
		return false, errors.New("start Guardrails as a non-root user so the container can read the private policy without running as root")
	}
	containerUser := fmt.Sprintf("%d:%d", uid, gid)
	if runtime.GOOS == "windows" {
		containerUser = "10001:10001"
	} else if uid < 0 || gid < 0 {
		return false, errors.New("cannot determine the non-root user for the Guardrails container")
	}
	if err := dockerReady(ctx); err != nil {
		return false, fmt.Errorf("docker is required for Guardrails: %w", err)
	}
	if !imageAvailable(ctx) {
		return false, errors.New("guardrails Docker image is not installed; run guardrail setup first")
	}
	if running, err := m.checkExistingServer(ctx, cfg); running || err != nil {
		return false, err
	}
	key, err := m.apiKey(ctx, cfg)
	if err != nil {
		return false, err
	}
	args := []string{
		"run", "-d", "--name", containerName,
		"--label", containerLabel,
		"--user", containerUser,
		"--publish", "127.0.0.1:" + strconv.Itoa(cfg.Port) + ":" + containerPort,
		"--mount", "type=bind,src=" + m.policyPath() + ",dst=" + containerPolicy + ",readonly",
		"--env", "NVIDIA_API_KEY",
		"--env", "MAIN_MODEL_ENGINE=nim",
		"--env", "MAIN_MODEL_BASE_URL=" + strings.TrimRight(cfg.Endpoint, "/"),
		imageName, "server", "--config", containerPolicy,
		"--port", containerPort, "--disable-chat-ui",
	}
	args, secretEnvironment, runtimePrepared, err := m.credentialArguments(key, args)
	if err != nil {
		return false, err
	}
	started := false
	defer func() { releaseFailedRuntimeCredential(runtimePrepared, started) }()

	if _, err := dockerOutput(ctx, secretEnvironment, args...); err != nil {
		return false, fmt.Errorf("start Guardrails container: %w", err)
	}
	if err := m.waitReady(ctx, cfg); err != nil {
		_, _ = dockerOutput(context.Background(), nil, "container", "stop", containerName)
		// Retain the stopped container so its logs are available for diagnosis.
		return false, err
	}
	started = true
	return true, nil
}

func (m Manager) checkExistingServer(ctx context.Context, cfg Config) (bool, error) {
	container, err := inspectContainer(ctx)
	if err != nil {
		return false, err
	}
	if container != nil {
		if !container.owned() {
			return false, fmt.Errorf("container %s already exists and is not managed by NOCA", containerName)
		}
		if container.State.Running {
			if m.configServed(ctx, cfg) {
				return true, nil
			}
			return false, fmt.Errorf("guardrails container is running but unhealthy; inspect docker logs %s", containerName)
		}
		if _, err := dockerOutput(ctx, nil, "container", "rm", containerName); err != nil {
			return false, fmt.Errorf("remove stopped Guardrails container: %w", err)
		}
	}
	connection, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Port)), 500*time.Millisecond)
	if err == nil {
		_ = connection.Close()
		return false, errors.New("guardrails port is occupied by another service")
	}
	return false, nil
}

func (m Manager) waitReady(ctx context.Context, cfg Config) error {
	readyCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for !m.configServed(readyCtx, cfg) {
		if readyCtx.Err() != nil {
			return fmt.Errorf("guardrails did not become ready; inspect docker logs %s", containerName)
		}
		container, err := inspectContainer(readyCtx)
		if err != nil || container == nil || !container.State.Running {
			return fmt.Errorf("guardrails container stopped before becoming ready; inspect docker logs %s", containerName)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := m.verifyCheck(ctx, cfg); err != nil {
		return fmt.Errorf("guardrails input check failed; inspect docker logs %s: %w", containerName, err)
	}
	return nil
}

func (m Manager) verifyCheck(ctx context.Context, cfg Config) error {
	requestBody, _ := json.Marshal(map[string]any{
		"model":      cfg.Model,
		"messages":   []map[string]string{{"role": "user", "content": "Hello"}},
		"guardrails": map[string]any{"config_id": ConfigID, "rail_types": []string{"input"}},
	})
	checkTimeout := 60 * time.Second
	if configured := time.Duration(cfg.TimeoutSeconds) * time.Second; configured > checkTimeout {
		checkTimeout = configured
	}
	checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(checkCtx, http.MethodPost, serviceURL(cfg)+"/v1/checks", bytes.NewReader(requestBody))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: checkTimeout}).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("/v1/checks returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&result); err != nil {
		return err
	}
	if result.Status != "passed" {
		return fmt.Errorf("/v1/checks returned %q for a benign probe", result.Status)
	}
	return nil
}

func (m Manager) Stop(ctx context.Context) (bool, error) {
	container, err := inspectContainer(ctx)
	if err != nil {
		return false, err
	}
	if container == nil {
		return false, m.releaseRuntimeCredential()
	}
	if !container.owned() {
		return false, fmt.Errorf("refusing to stop container %s: it is not managed by NOCA", containerName)
	}
	if !container.State.Running {
		return false, m.releaseRuntimeCredential()
	}
	if _, err := dockerOutput(ctx, nil, "container", "stop", "--time", "10", containerName); err != nil {
		return false, fmt.Errorf("stop Guardrails container: %w", err)
	}
	return true, m.releaseStoppedRuntimeCredential(ctx)
}

func releaseFailedRuntimeCredential(prepared, started bool) {
	if !prepared || started {
		return
	}
	container, err := inspectContainer(context.Background())
	if err == nil && (container == nil || (container.owned() && !container.State.Running)) {
		_ = credentials.ReleaseRuntime("guardrail-api-key")
	}
}
func (m Manager) credentialArguments(key string, args []string) ([]string, []string, bool, error) {
	if !credentialStorageEnabled(filepath.Dir(m.Root)) {
		return args, []string{"NVIDIA_API_KEY=" + key}, false, nil
	}
	file, err := credentials.Materialize("guardrail-api-key", []byte(key))
	if err != nil {
		return nil, nil, false, err
	}
	return secureGuardrailArguments(args, file), nil, true, nil
}
func secureGuardrailArguments(args []string, file string) []string {
	filtered := []string{}
	for n := 0; n < len(args); n++ {
		if args[n] == "--env" && n+1 < len(args) && args[n+1] == "NVIDIA_API_KEY" {
			n++
			continue
		}
		filtered = append(filtered, args[n])
	}
	args = filtered
	imageIndex := 0
	for n, arg := range args {
		if arg == imageName {
			imageIndex = n
			break
		}
	}
	options := []string{"--mount", "type=bind,src=" + file + ",dst=/run/noca-api-key,readonly", "--entrypoint", "python"}
	prefix := append([]string{}, args[:imageIndex]...)
	prefix = append(prefix, options...)
	wrapper := "import os,pathlib;os.environ['NVIDIA_API_KEY']=pathlib.Path('/run/noca-api-key').read_text();os.execvp('nemoguardrails',['nemoguardrails',*__import__('sys').argv[1:]])"
	prefix = append(prefix, imageName, "-c", wrapper)
	args = append(prefix, args[imageIndex+1:]...)
	return args
}

func (m Manager) releaseStoppedRuntimeCredential(ctx context.Context) error {
	if credentialStorageEnabled(filepath.Dir(m.Root)) {
		observed, err := inspectContainer(ctx)
		if err != nil {
			return err
		}
		if observed != nil && observed.State.Running {
			return errors.New("guardrails container is still running; runtime credential retained")
		}
		if err := credentials.ReleaseRuntime("guardrail-api-key"); err != nil {
			return err
		}
	}
	return nil
}

func (m Manager) releaseRuntimeCredential() error {
	if credentialStorageEnabled(filepath.Dir(m.Root)) {
		return credentials.ReleaseRuntime("guardrail-api-key")
	}
	return nil
}
