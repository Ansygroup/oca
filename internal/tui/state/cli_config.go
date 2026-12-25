// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"ansy/oca/internal/config"
)

const routerConfigOrigin = "router config"

func (b *CLIBackend) effectiveConfig(snap LifecycleSnapshot) []ConfigNode {
	configFile, configOrigin := b.effectiveConfigFile()
	serviceBinaries, serviceOrigin := serviceBinariesPath(configFile)

	return []ConfigNode{
		branch("tui",
			leaf("mode", "live", "runtime"),
			leaf("refresh_interval", "5s", "default"),
			leaf("command_boundary", "subprocess", "runtime"),
			leaf("config_file", configFile, configOrigin),
		),
		branch("tasks",
			leaf("timeout_seconds", "240", "default"),
			leaf("planning_route", "noca/planning", routeOrigin(snap, "noca/planning")),
			leaf("general_route", "noca/general", routeOrigin(snap, "noca/general")),
			leaf("cua_route", "noca/cua", routeOrigin(snap, "noca/cua")),
			leaf("required_roles", "terminal, computer", "default"),
		),
		branch("sandboxes",
			leaf("registered", strconv.Itoa(len(snap.Sandboxes)), "registry"),
			leaf("bindings", strconv.Itoa(len(snap.Bindings)), "bindings registry"),
			leaf("default_region", "local", "default"),
			leaf("gateway", "openshell", "runtime"),
			leaf("bridge_port", "8765", "default"),
			leaf("roles", "terminal, browser, computer", "default"),
		),
		branch("vms",
			leaf("registered", strconv.Itoa(len(snap.BYOVMs)), "registry"),
			leaf("default_kind", "multipass", "default"),
			leaf("default_user", "ubuntu", "default"),
			leaf("default_ssh_port", "22", "default"),
			leaf("service_binaries_path", serviceBinaries, serviceOrigin),
		),
		branch("inference",
			leaf("router", firstNonEmpty(snap.Router, "unknown"), "runtime"),
			leaf("auth", firstNonEmpty(snap.AuthStatus, "unknown"), "runtime"),
			leaf("health", firstNonEmpty(snap.RouterHealth, "ok"), "runtime"),
			leaf("providers", strconv.Itoa(len(snap.Providers)), routerConfigOrigin),
			leaf("routes", strconv.Itoa(len(snap.Routes)), routerConfigOrigin),
			providerConfigNodes(snap.Providers),
			routeConfigNodes(snap.Routes),
		),
		branch("logs",
			leaf("retained_lines", "10000", "default"),
			leaf("progress_source", "subprocess stderr", "runtime"),
			leaf("router_log", config.RouterLogPath(), "path"),
		),
		branch("paths",
			leaf("config_dir", config.Dir(), "path"),
			leaf("config_file", configFile, configOrigin),
			leaf("sandboxes", config.SandboxesPath(), "path"),
			leaf("bindings", config.FilePath("bindings.yaml"), "path"),
			leaf("vms", config.VMsPath(), "path"),
			leaf("router_config", config.RouterConfigPath(), "path"),
			leaf("router_pid", config.RouterPIDPath(), "path"),
			leaf("router_log", config.RouterLogPath(), "path"),
			leaf("known_hosts", config.KnownHostsPath(), "path"),
			leaf("cache", config.CacheDir(), "path"),
		),
	}
}

func providerConfigNodes(providers []Provider) ConfigNode {
	children := make([]ConfigNode, 0, len(providers))
	for _, provider := range providers {
		children = append(children, branch(provider.Name,
			leaf("type", provider.Type, routerConfigOrigin),
			leaf("endpoint", provider.Endpoint, routerConfigOrigin),
			leaf("key", provider.KeyLabel, routerConfigOrigin),
			leaf("status", provider.Status, "runtime"),
			leaf("models", strings.Join(provider.Models, ", "), routerConfigOrigin),
		))
	}
	if len(children) == 0 {
		children = append(children, leaf("configured", "0", routerConfigOrigin))
	}
	return branch("provider_details", children...)
}

func routeConfigNodes(routes []Route) ConfigNode {
	children := make([]ConfigNode, 0, len(routes))
	for _, route := range routes {
		children = append(children, branch(route.Alias,
			leaf("provider", string(route.ProviderID), routerConfigOrigin),
			leaf("model", route.Model, routerConfigOrigin),
			leaf("timeout_seconds", strconv.Itoa(route.TimeoutSec), routerConfigOrigin),
		))
	}
	if len(children) == 0 {
		children = append(children, leaf("configured", "0", routerConfigOrigin))
	}
	return branch("route_details", children...)
}

func routeOrigin(snap LifecycleSnapshot, alias string) string {
	for _, route := range snap.Routes {
		if route.Alias == alias {
			return routerConfigOrigin
		}
	}
	return "default"
}

func (b *CLIBackend) effectiveConfigFile() (string, string) {
	if b != nil && strings.TrimSpace(b.ConfigFile) != "" {
		return strings.TrimSpace(b.ConfigFile), firstNonEmpty(b.ConfigFileOrigin, "flag")
	}
	return config.FilePath("config.yaml"), "default"
}

func configFileFromBaseArgs(args []string) (string, string) {
	for i, arg := range args {
		switch {
		case arg == "--config" && i+1 < len(args):
			return args[i+1], "flag"
		case strings.HasPrefix(arg, "--config="):
			return strings.TrimPrefix(arg, "--config="), "flag"
		}
	}
	return config.FilePath("config.yaml"), "default"
}

func serviceBinariesPath(configFile string) (string, string) {
	if value := strings.TrimSpace(os.Getenv("SERVICE_BINARIES_PATH")); value != "" {
		return value, "env:SERVICE_BINARIES_PATH"
	}
	value, ok := configFileString(configFile, "service_binaries_path")
	if ok && value != "" {
		return value, "config file"
	}
	return "not configured", "unset"
}

func configFileString(path, key string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var values map[string]any
	if err := yaml.Unmarshal(data, &values); err != nil {
		return "", false
	}
	value, ok := values[key]
	if !ok {
		return "", false
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed), true
	default:
		return strings.TrimSpace(fmt.Sprint(typed)), true
	}
}

func branch(key string, children ...ConfigNode) ConfigNode {
	return ConfigNode{Key: key, Children: children}
}

func leaf(key, value, origin string) ConfigNode {
	return ConfigNode{Key: key, Value: firstNonEmpty(value, "-"), Origin: firstNonEmpty(origin, "runtime")}
}
