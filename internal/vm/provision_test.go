// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"strings"
	"testing"
)

func TestBuildCloudInitStaysMinimalAndDoesNotProvisionDesktopPackages(t *testing.T) {
	got, err := BuildCloudInit(CloudInitOptions{
		Username: "ubuntu",
	})
	if err != nil {
		t.Fatalf("BuildCloudInit() error = %v", err)
	}

	wantSnippets := []string{
		"#cloud-config",
		"package_update: false",
		"package_upgrade: false",
	}
	for _, snippet := range wantSnippets {
		if !strings.Contains(got, snippet) {
			t.Fatalf("cloud-init missing %q\n--- cloud-init ---\n%s", snippet, got)
		}
	}
	for _, unwanted := range []string{
		"ssh_pwauth:",
		"chpasswd:",
		"users:",
		"name: ubuntu",
		"sudo: ALL=(ALL) NOPASSWD:ALL",
		"lock_passwd: false",
		"xfce4",
		"tigervnc-standalone-server",
		"noca-vnc.service",
		"vncpasswd -f",
	} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("cloud-init unexpectedly contained %q\n--- cloud-init ---\n%s", unwanted, got)
		}
	}
}
