// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerDevelopmentTagRequiresAvailableArtifact(t *testing.T) {
	for _, tag := range []string{"controllers-dev-1.2.3", "controllers-dev-bad", "dev-1.2", " vdev-bad "} {
		for _, operation := range []string{"create", "add-byovm", "add-local"} {
			for _, scenario := range []string{"missing", "expired", "download-denied"} {
				t.Run(tag+"/"+operation+"/"+scenario, func(t *testing.T) {
					testManagerUnavailableDevelopmentArtifact(t, tag, operation, scenario)
				})
			}
		}
	}
}

func testManagerUnavailableDevelopmentArtifact(t *testing.T, tag, operation, scenario string) {
	t.Helper()
	t.Setenv("GH_TOKEN", "test-token")
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	mp := &fakeMultipass{state: MultipassStateStopped, info: MultipassInfo{IPv4: "192.0.2.10"}}
	manager := &Manager{Store: store, Multipass: mp, Validator: &fakeValidator{}, IDGenerator: func() string { return "vm-dev-artifact-check" }}
	_, _, installer, status := configureCreateServiceDeployment(t, manager, "linux-arm64")
	status.active = true
	requests := 0
	manager.ServicePackages = ServicePackageManager{
		CacheDir:           t.TempDir(),
		ResolveGitHubToken: func(context.Context) (string, error) { return "test-token", nil },
		HTTPClient:         &http.Client{Transport: unavailableDevelopmentArtifactTransport(t, tag, scenario, &requests)},
	}
	var err error
	if operation == "create" {
		_, err = manager.Create(t.Context(), CreateOptions{NOCAServicesVersion: tag})
	} else {
		kind := KindBYOVM
		if operation == "add-local" {
			kind = KindLocal
		}
		_, err = manager.Add(t.Context(), AddOptions{Kind: kind, DisplayName: "dev-artifact-host", Address: "192.0.2.10", Username: "ubuntu", Port: 22, NOCAServicesVersion: tag})
	}
	want := "missing or expired"
	wantRequests := 1
	if scenario == "download-denied" {
		want = "403"
		wantRequests = 3
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if requests != wantRequests {
		t.Fatalf("artifact requests = %d, want %d", requests, wantRequests)
	}
	if status.calls != 0 || installer.calls != 0 || installer.refreshCalls != 0 {
		t.Fatalf("unavailable dev build reused or changed services: status=%d install=%d refresh=%d", status.calls, installer.calls, installer.refreshCalls)
	}
	records, err := store.Load()
	if err != nil || len(records) != 0 {
		t.Fatalf("unexpected registration: %v, %v", records, err)
	}
	if operation == "create" && (len(mp.deleteNames) != 1 || mp.deleteNames[0] != "vm-dev-artifact-check") {
		t.Fatalf("failed clone not cleaned up, or base removed: %v", mp.deleteNames)
	}
}

func unavailableDevelopmentArtifactTransport(t *testing.T, tag, scenario string, requests *int) http.RoundTripper {
	t.Helper()
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		(*requests)++
		switch req.URL.Path {
		case "/repos/NVIDIA/NOCA/actions/artifacts":
			name := "signed-controllers-" + normalizeDevelopmentServiceVersion(tag) + "-linux-arm64"
			if req.URL.Query().Get("name") != name {
				t.Fatalf("wrong artifact requested: %s", req.URL)
			}
			var artifacts []githubActionsArtifact
			if scenario != "missing" {
				artifacts = []githubActionsArtifact{actionsTestArtifact(1, name, scenario == "expired")}
			}
			return jsonValueResponse(t, req, 200, map[string]any{"artifacts": artifacts}), nil
		case "/repos/NVIDIA/NOCA/actions/runs/1":
			return jsonValueResponse(t, req, 200, actionsTestRun()), nil
		case "/repos/NVIDIA/NOCA/actions/artifacts/1/zip":
			return byteResponse(req, http.StatusForbidden, []byte("artifact download denied")), nil
		default:
			t.Fatalf("unexpected artifact request: %s", req.URL)
			return nil, fmt.Errorf("unexpected request")
		}
	})
}
