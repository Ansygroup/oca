// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
)

// DirName is the default directory under the operator's home.
const DirName = ".oca"

// LegacyDirName is the pre-detachment config directory, read as a fallback
// so existing installs keep working after the rename.
const LegacyDirName = ".noca"

// Dir returns the OCA config directory (~/.oca), falling back to the
// legacy ~/.noca when only that exists.
func Dir() string {
	if root := os.Getenv("OCA_CREDENTIAL_ROOT"); root != "" {
		return root
	}
	if root := os.Getenv("NOCA_CREDENTIAL_ROOT"); root != "" {
		return root
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, DirName)
	if _, err := os.Stat(dir); err != nil {
		legacy := filepath.Join(home, LegacyDirName)
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return dir
}

// FilePath returns the full path to a config file inside the OCA config directory.
func FilePath(name string) string {
	return filepath.Join(Dir(), name)
}

// EnsureDir creates a directory path when needed and returns it.
func EnsureDir(path string) (string, error) {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// CacheDir returns the local OCA cache root.
func CacheDir() string {
	return FilePath("cache")
}

// ServicePackagesCacheDir returns the local cache directory for downloaded
// NOCA service archives.
func ServicePackagesCacheDir() string {
	return filepath.Join(CacheDir(), "services")
}

// ServiceTLSDir returns the local root for public VM service trust material.
func ServiceTLSDir() string {
	return filepath.Join(Dir(), "service-tls")
}

// MCPDir returns the local MCP configuration directory.
func MCPDir() string {
	return filepath.Join(Dir(), "mcp")
}

// MCPServersRegistryPath returns the local MCP server registry file.
func MCPServersRegistryPath() string {
	return filepath.Join(MCPDir(), "servers.yaml")
}

// OpenShellCacheDir returns the per-version OpenShell cache directory.
func OpenShellCacheDir(version, platform string) string {
	return filepath.Join(Dir(), "openshell", version, platform)
}

// OpenShellRootDir is the root for pinned binaries and gateway state.
func OpenShellRootDir() string { return filepath.Join(Dir(), "openshell") }

// OperationsDir contains durable, recoverable operation records outside the
// resource-specific directories those operations may remove.
func OperationsDir() string { return filepath.Join(Dir(), "operations") }

// OpenShellGatewayDir contains the one gateway managed by NOCA.
func OpenShellGatewayDir() string { return filepath.Join(OpenShellRootDir(), "gateway") }

func OpenShellGatewayManifestPath() string {
	return filepath.Join(OpenShellGatewayDir(), "manifest.yaml")
}

func OpenShellMutationLockPath() string { return filepath.Join(OpenShellRootDir(), ".mutation.lock") }

func InstallationIDPath() string { return filepath.Join(Dir(), "installation-id") }

func InstallationIDLockPath() string { return filepath.Join(Dir(), ".installation-id.lock") }

// SandboxPackageCacheDir returns the extracted sandbox package cache root.
func SandboxPackageCacheDir(packageHash string) string {
	return filepath.Join(CacheDir(), "sandbox-packages", packageHash)
}

// SandboxesPath returns the persisted sandbox registry file.
func SandboxesPath() string {
	return FilePath("sandboxes.yaml")
}

// RouterConfigPath returns the path to the router config file.
func RouterConfigPath() string {
	return FilePath("router.yaml")
}

// RouterPIDPath returns the path to the router PID file.
func RouterPIDPath() string {
	return FilePath("router.pid")
}

// RouterLogPath returns the path to the router log file.
func RouterLogPath() string {
	return FilePath("router.log")
}

// KnownHostsPath returns the managed SSH known_hosts file path.
func KnownHostsPath() string {
	return FilePath("known_hosts")
}

// VMsPath returns the persisted VM registry file.
func VMsPath() string {
	return FilePath("vms.yaml")
}

// CredentialsPath returns the persisted VM credentials file.
func CredentialsPath() string {
	return FilePath("credentials.json")
}
