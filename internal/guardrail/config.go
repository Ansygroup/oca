// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guardrail

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"ansy/oca/internal/credentials"
	"go.yaml.in/yaml/v3"
)

const (
	Version         = "0.24.1"
	ConfigID        = "noca-input"
	DefaultEndpoint = "https://integrate.api.nvidia.com/v1"
)

var environmentVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type Config struct {
	Model            string `yaml:"model" json:"model"`
	Endpoint         string `yaml:"endpoint" json:"endpoint"`
	APIKeyEnv        string `yaml:"api_key_env" json:"api_key_env"`
	CredentialRef    string `yaml:"credential_ref,omitempty" json:"credential_ref,omitempty"`
	CredentialSource string `yaml:"credential_source" json:"credential_source"`
	Port             int    `yaml:"port" json:"port"`
	TimeoutSeconds   int    `yaml:"timeout_seconds" json:"timeout_seconds"`
}

func DefaultConfig() Config {
	return Config{Model: "meta/llama-3.3-70b-instruct", Endpoint: DefaultEndpoint, APIKeyEnv: "NVIDIA_API_KEY", CredentialSource: "env", Port: 8000, TimeoutSeconds: 30}
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.Model) == "" {
		return errors.New("guardrail model is required")
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("guardrail endpoint must be an absolute HTTP(S) API base URL without credentials, query, or fragment")
	}
	if u.Hostname() == "inference.local" || u.Hostname() == "host.openshell.internal" {
		return errors.New("guardrail endpoint must not route back through NOCA")
	}
	if u.Hostname() == "integrate.api.nvidia.com" && strings.TrimRight(u.Path, "/") != "/v1" {
		return errors.New("NVIDIA Guardrails endpoint must include /v1")
	}
	return c.validateCredentialsAndLimits()
}

func (c Config) validateCredentialsAndLimits() error {
	if !environmentVariableName.MatchString(c.APIKeyEnv) {
		return errors.New("guardrail API key environment variable name is invalid")
	}
	if c.CredentialSource != "" && c.CredentialSource != "env" && c.CredentialSource != "file" && c.CredentialSource != "store" {
		return errors.New("guardrail credential source must be env, file, or store")
	}
	if c.CredentialSource == "store" && !credentials.ValidReference(c.CredentialRef) {
		return errors.New("guardrail credential reference is invalid")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("guardrail port must be between 1 and 65535")
	}
	if c.TimeoutSeconds < 1 {
		return errors.New("guardrail timeout must be positive")
	}
	return nil
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read guardrail config: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode guardrail config: %w", err)
	}
	return cfg, cfg.Validate()
}

func Save(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode guardrail config: %w", err)
	}
	return writePrivateFile(path, data)
}

func writePrivateFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".guardrail-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
