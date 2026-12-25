// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevelopmentServiceDownloadAndCache(t *testing.T) {
	for _, platform := range []string{"linux-x86_64", "linux-arm64", "windows", "macos-arm64"} {
		for _, prefix := range []string{"controllers-", "", "v"} {
			t.Run(platform+prefix, func(t *testing.T) {
				testDevelopmentDownloadAndCache(t, platform, prefix, "dev-1.2.3")
			})
		}
	}
}

func TestDevelopmentServiceNonSemverArtifact(t *testing.T) {
	testDevelopmentDownloadAndCache(t, "linux-arm64", "controllers-", "dev-custom")
}

func testDevelopmentDownloadAndCache(t *testing.T, platform, prefix, version string) {
	trustTestServiceSigningKey(t)
	t.Setenv("GH_TOKEN", "test-token")
	release, archive, manifest := signedGitHubReleaseFixture(t, platform, version)
	payload, err := verifyServicePackageEnvelope(manifest)
	if err != nil {
		t.Fatal(err)
	}
	payload.Build.SourceRef = "controllers-" + version
	manifest, err = signTestServicePayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	fileName := release.Assets[0].Name
	bundle := actionsWrapperZIP(t, map[string]string{fileName: string(archive), fileName + servicePackageManifestSuffix: string(manifest)})
	requests := 0
	manager := ServicePackageManager{CacheDir: t.TempDir(), AWS: true, HTTPClient: &http.Client{Transport: actionsSuccessTransport(t, platform, version, bundle, &requests)}}
	ref, err := manager.Ensure(t.Context(), platform, prefix+version)
	if err != nil {
		t.Fatal(err)
	}
	assertVerifiedServiceCache(t, ref)
	if requests != 3 {
		t.Fatalf("requests = %d", requests)
	}
	if _, err := manager.Ensure(t.Context(), platform, prefix+version); err != nil {
		t.Fatal(err)
	}
	if requests != 3 {
		t.Fatal("cache reuse contacted GitHub")
	}
}

func TestDevelopmentServiceFailures(t *testing.T) {
	for _, scenario := range []string{"missing", "expired", "unauthenticated", "tampered", "wrong-ref", "wrong-workflow", "running", "failed", "wrong-commit", "wrong-run"} {
		t.Run(scenario, func(t *testing.T) {
			testDevelopmentFailure(t, scenario)
		})
	}
}

func testDevelopmentFailure(t *testing.T, scenario string) {
	trustTestServiceSigningKey(t)
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GITHUB_TOKEN", "")
	if scenario == "unauthenticated" {
		t.Setenv("GH_TOKEN", "")
	}
	release, archive, manifest := signedGitHubReleaseFixture(t, "linux-arm64", "dev-1.2.3")
	payload, err := verifyServicePackageEnvelope(manifest)
	if err != nil {
		t.Fatal(err)
	}
	payload.Build.SourceRef = "controllers-dev-1.2.3"
	if scenario == "wrong-ref" {
		payload.Build.SourceRef = "controllers-dev-9.9.9"
	}
	if scenario == "wrong-commit" {
		payload.Build.SourceCommit = "other"
	}
	if scenario == "wrong-run" {
		payload.Build.PipelineID = "999"
	}
	manifest, err = signTestServicePayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	if scenario == "tampered" {
		archive = append(archive, 'x')
	}
	name := release.Assets[0].Name
	bundle := actionsWrapperZIP(t, map[string]string{name: string(archive), name + servicePackageManifestSuffix: string(manifest)})
	cache := t.TempDir()
	manager := ServicePackageManager{CacheDir: cache, ResolveGitHubToken: func(context.Context) (string, error) { return "", nil }, HTTPClient: &http.Client{Transport: actionsFailureTransport(t, scenario, bundle)}}
	_, err = manager.Ensure(t.Context(), "linux-arm64", "controllers-dev-1.2.3")
	if err == nil {
		t.Fatal("accepted invalid dev artifact")
	}
	want := map[string]string{"missing": "missing or expired", "expired": "missing or expired", "unauthenticated": "read access", "tampered": "SHA-256", "wrong-ref": "inconsistent build identity", "wrong-workflow": "completed successful", "running": "completed successful", "failed": "completed successful", "wrong-commit": "selected workflow run", "wrong-run": "selected workflow run"}[scenario]
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want %s", err, want)
	}
	if _, err := os.Stat(filepath.Join(cache, name)); !os.IsNotExist(err) {
		t.Fatal("published invalid archive")
	}
}

func TestDevelopmentArtifactRejectsUnexpectedEntries(t *testing.T) {
	for _, files := range []map[string]string{
		{"package.tar.gz": "archive"},
		{"../package.tar.gz": "archive", "package.tar.gz.manifest.json": "manifest"},
		{"package.tar.gz": "archive", "package.tar.gz.manifest.json": "manifest", "extra": "extra"},
		{"package.tar.gz": "archive", "package.tar.gz.manifest.json": strings.Repeat("x", maxServicePackageManifestBytes+1)},
	} {
		directory := t.TempDir()
		bundle := filepath.Join(directory, "bundle.zip")
		if err := os.WriteFile(bundle, actionsWrapperZIP(t, files), 0600); err != nil {
			t.Fatal(err)
		}
		if err := extractDevelopmentPair(t.Context(), bundle, filepath.Join(directory, "package.tar.gz"), filepath.Join(directory, "package.tar.gz.manifest.json")); err == nil {
			t.Fatal("accepted invalid wrapper")
		}
	}
}

func TestDevelopmentVersionContract(t *testing.T) {
	for version, want := range map[string]bool{"dev-1.2.3": true, "dev-1.2.3-rc.1": true, "dev-custom": true, "dev-1.2": true, "1.2.3": false, "1.2.3-dev-v20": false, "dev-1.2.3-..": false} {
		if got := isDevelopmentServiceVersion(version); got != want {
			t.Errorf("%s: %v", version, got)
		}
	}
	// A release source_ref cannot authenticate a development package.
	var payload signedServicePackagePayload
	data := `{"artifact":{"version":"dev-1.2.3"},"build":{"system":"github-actions","project_id":"1","project_path":"NVIDIA/NOCA","source_commit":"abc","source_ref":"vdev-1.2.3","pipeline_id":"1","pipeline_url":"url","job_id":"sign","job_url":"url"}}`
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		t.Fatal(err)
	}
	if err := validateSignedServiceBuild(payload); err == nil {
		t.Fatal("accepted release provenance for dev package")
	}
}

func actionsWrapperZIP(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func actionsTestArtifact(id int64, name string, expired bool) githubActionsArtifact {
	a := githubActionsArtifact{ID: id, Name: name, Expired: expired}
	a.WorkflowRun.ID = 1
	return a
}
func actionsTestRun() map[string]any {
	return map[string]any{"id": 1, "path": ".github/workflows/build-controllers-dev.yml", "event": "push", "status": "completed", "conclusion": "success", "head_sha": strings.Repeat("a", 40), "repository": map[string]string{"full_name": "NVIDIA/NOCA"}}
}

func TestDevelopmentCreateReinstallsOnExistingBase(t *testing.T) {
	packages := &fakeServicePackages{ref: ServicePackageRef{Version: "dev-1.2.3"}}
	installer := &fakeServiceInstaller{}
	checker := &fakeServiceStatusChecker{active: true}
	w := vmCreateWorkflow{
		manager:                  &Manager{Store: NewFileStore(filepath.Join(t.TempDir(), "vms.yaml")), ServicePackages: packages, ServiceInstaller: installer, ServiceStatusChecker: checker},
		requestedServicesVersion: "controllers-dev-1.2.3", baseExists: true, platform: "linux-arm64", progress: newCreateProgressReporter(nil),
	}
	version, reused, err := w.deployServices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if reused || version != "dev-1.2.3" || installer.calls != 1 || packages.calls != 1 || checker.calls != 0 {
		t.Fatalf("dev package not installed: %s reused=%v", version, reused)
	}
}

func TestDevelopmentAddDoesNotReuseActiveServices(t *testing.T) {
	checker := &fakeServiceStatusChecker{active: true}
	w := vmAddWorkflow{manager: &Manager{ServiceStatusChecker: checker}, requestedServicesVersion: "controllers-dev-1.2.3"}
	active, _, err := w.refreshActiveServices(t.Context(), SSHConnectionInfo{}, "linux-arm64", "", nil)
	if err != nil || active || checker.calls != 0 {
		t.Fatalf("dev registration reused existing services: %v", err)
	}
}

func TestDevelopmentUnsafeTagDoesNotDownload(t *testing.T) {
	for _, tag := range []string{"controllers-dev-../bad", "dev-/bad", "vdev-bad tag"} {
		m := ServicePackageManager{CacheDir: t.TempDir(), HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		})}}
		if _, err := m.Ensure(t.Context(), "linux-arm64", tag); err == nil || !strings.Contains(err.Error(), "invalid service package version") {
			t.Fatalf("tag %s: %v", tag, err)
		}
	}
}

func actionsSuccessTransport(t *testing.T, platform, version string, bundle []byte, requests *int) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {

		(*requests)++
		assertGitHubRequestHeader(t, req, "Authorization", "Bearer test-token")
		assertGitHubRequestHeader(t, req, "Accept", "application/vnd.github+json")
		switch req.URL.Path {
		case "/repos/NVIDIA/NOCA/actions/artifacts":
			want := "signed-controllers-" + version + "-" + platform
			if req.URL.Query().Get("name") != want {
				t.Fatalf("query: %s", req.URL)
			}
			return jsonValueResponse(t, req, 200, map[string]any{"artifacts": []githubActionsArtifact{actionsTestArtifact(1, want, false), actionsTestArtifact(2, want, false)}}), nil
		case "/repos/NVIDIA/NOCA/actions/runs/1":
			return jsonValueResponse(t, req, 200, actionsTestRun()), nil
		case "/repos/NVIDIA/NOCA/actions/artifacts/2/zip":
			return byteResponse(req, 200, bundle), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, fmt.Errorf("unexpected request")
		}
	})
}

func actionsFailureTransport(t *testing.T, scenario string, bundle []byte) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {

		if strings.HasSuffix(req.URL.Path, "/actions/artifacts") {
			artifacts := []githubActionsArtifact{actionsTestArtifact(1, "signed-controllers-dev-1.2.3-linux-arm64", scenario == "expired")}
			if scenario == "missing" {
				artifacts = nil
			}
			return jsonValueResponse(t, req, 200, map[string]any{"artifacts": artifacts}), nil
		}
		if strings.HasSuffix(req.URL.Path, "/runs/1") {
			run := actionsFailureRun(scenario)
			return jsonValueResponse(t, req, 200, run), nil
		}
		if strings.HasSuffix(req.URL.Path, "/1/zip") {
			return byteResponse(req, 200, bundle), nil
		}
		t.Fatalf("unexpected fallback: %s", req.URL)
		return nil, fmt.Errorf("unexpected request")
	})
}

func actionsFailureRun(scenario string) map[string]any {
	run := actionsTestRun()
	if scenario == "wrong-workflow" {
		run["path"] = "other.yml"
	}
	if scenario == "running" {
		run["status"] = "in_progress"
	}
	if scenario == "failed" {
		run["conclusion"] = "failure"
	}
	return run
}
