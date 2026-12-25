// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package systemcmd

import (
	"fmt"
	"os"
	"runtime"
)

var trustedLSOFPaths = []string{
	"/usr/bin/lsof",
	"/usr/sbin/lsof",
}

var trustedAWSCLIPaths = []string{
	"/usr/local/bin/aws",
	"/usr/bin/aws",
}

var trustedDockerPaths = []string{
	"/usr/bin/docker",
	"/usr/local/bin/docker",
	"/opt/homebrew/bin/docker",
	"/Applications/Docker.app/Contents/Resources/bin/docker",
	`C:\Program Files\Docker\Docker\resources\bin\docker.exe`,
}

var trustedCosignPaths = []string{
	"/usr/bin/cosign",
	"/usr/local/bin/cosign",
	"/opt/homebrew/bin/cosign",
	`C:\Program Files\Cosign\cosign.exe`,
}

var trustedGitHubCLIPaths = []string{
	"/usr/bin/gh",
	"/usr/local/bin/gh",
	"/opt/homebrew/bin/gh",
	`C:\Program Files\GitHub CLI\gh.exe`,
}

// LSOFPath returns lsof only from trusted system directories and never
// consults the process PATH.
func LSOFPath() (string, error) {
	return trustedExecutablePath("lsof", trustedLSOFPaths)
}

// AWSCLIPath returns the AWS CLI only from trusted system directories and
// never consults the process PATH.
func AWSCLIPath() (string, error) {
	return trustedExecutablePath("AWS CLI", trustedAWSCLIPaths)
}

// DockerPath returns Docker only from known installation locations, without
// consulting the process PATH.
func DockerPath() (string, error) {
	return trustedExecutablePath("Docker CLI", trustedDockerPaths)
}

// CosignPath selects a fixed installation path, not the inherited PATH.
func CosignPath() (string, error) {
	return trustedExecutablePath("Cosign", trustedCosignPaths)
}

// GitHubCLIPath selects a known GitHub CLI installation, not the inherited PATH.
func GitHubCLIPath() (string, error) {
	return trustedExecutablePath("GitHub CLI", trustedGitHubCLIPaths)
}

func trustedExecutablePath(name string, paths []string) (string, error) {
	for _, path := range paths {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0) {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s not found in trusted system directories", name)
}
