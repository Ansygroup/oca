// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"bytes"
	"context"
	"errors"
	"ansy/oca/internal/config"
	"ansy/oca/internal/credentials"
	"strings"
	"testing"
)

func TestCredentialPreStartUsesPersistedNOCAExecutable(t *testing.T) {
	manifest := testOwnedManifest(t, "linux")
	credentialStorageEnabled = func(string) bool { return true }
	manager := Manager{GOOS: "linux", executablePath: func() (string, error) { return "/opt/NOCA Tools/noca", nil }}
	planned, data, err := manager.renderServiceDefinition(manifest)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := quoteSystemdValue("/opt/NOCA Tools/noca", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ExecStartPre="+expected+" credentials prepare-gateway") {
		t.Fatal("wrong credential executable", string(data))
	}
	if planned.CredentialCLIPath != "/opt/NOCA Tools/noca" {
		t.Fatal("executable was not persisted")
	}
	root, _ := quoteSystemdValue(credentials.DefaultRoot(), true)
	path, _ := quoteSystemdValue(config.OpenShellGatewayManifestPath(), true)
	if !strings.Contains(string(data), "--manifest "+path+" --root "+root) {
		t.Fatal("credential state scope lost")
	}
	manager.executablePath = func() (string, error) {
		t.Error("re-render consulted current CLI path")
		return "", errors.New("unexpected")
	}
	_, again, err := manager.renderServiceDefinition(planned)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("service ownership changed across CLI invocations", err)
	}
}

func TestCredentialValidationHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	manifest := Manifest{Lifecycle: LifecycleProvisioning}
	if err := validateCredentialSet(ctx, manifest); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if generate, err := credentialsNeedGeneration(ctx, manifest); generate || !errors.Is(err, context.Canceled) {
		t.Fatal(generate, err)
	}
}
