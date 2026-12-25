// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeS3Downloader struct {
	source      string
	destination string
	archive     []byte
	err         error
}

func TestLocalHTTPSServiceArchive(t *testing.T) {
	archive := os.Getenv("NOCA_TEST_SERVICE_ARCHIVE")
	if archive == "" {
		t.Skip("no local archive supplied")
	}
	if err := validateServiceTransportManifest(archive); err != nil {
		t.Fatal(err)
	}
}

func TestValidateServiceTransportManifestAcceptsRequiredMapping(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "services.tar.gz")
	archive := mustTarGzArchiveBytes(t, map[string]string{
		"run_executables.sh":     "#!/bin/sh\n",
		"service-transport.json": `{"version":1,"services":{"computer_use":"https","browser_use":"https","terminal_use":"https"}}`,
	})
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := validateServiceTransportManifest(archivePath); err != nil {
		t.Fatalf("validateServiceTransportManifest() error = %v", err)
	}
}

func TestValidateServiceTransportManifestRejectsUnsupportedServiceMapping(t *testing.T) {
	for _, tc := range []struct {
		name     string
		manifest string
	}{
		{name: "legacy HTTP computer", manifest: `{"version":1,"services":{"computer_use":"http","browser_use":"https","terminal_use":"https"}}`},
		{name: "partial", manifest: `{"version":1,"services":{"computer_use":"https","browser_use":"https"}}`},
		{name: "unsupported transport", manifest: `{"version":1,"services":{"computer_use":"https","browser_use":"http","terminal_use":"https"}}`},
		{name: "extra service", manifest: `{"version":1,"services":{"computer_use":"https","browser_use":"https","terminal_use":"https","other":"https"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archivePath := filepath.Join(t.TempDir(), "services.tar.gz")
			archive := mustTarGzArchiveBytes(t, map[string]string{
				"run_executables.sh":     "#!/bin/sh\n",
				"service-transport.json": tc.manifest,
			})
			if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}

			if err := validateServiceTransportManifest(archivePath); err == nil || !strings.Contains(err.Error(), "unsupported service mapping") {
				t.Fatalf("validateServiceTransportManifest() error = %v, want unsupported mapping", err)
			}
		})
	}
}

func TestValidateServiceTransportManifestRequiresManifest(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "services.tar.gz")
	archive := mustTarGzArchiveBytes(t, map[string]string{
		"run_executables.sh":     "#!/bin/sh\n",
		"service-transport.json": "",
	})
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := validateServiceTransportManifest(archivePath); err == nil || !strings.Contains(err.Error(), "missing required") {
		t.Fatalf("validateServiceTransportManifest() error = %v, want missing manifest", err)
	}
}

func (f *fakeS3Downloader) Download(_ context.Context, source, destination string) error {
	if f.err != nil {
		return f.err
	}
	if strings.HasSuffix(source, servicePackageManifestSuffix) {
		manifest, err := signedTestManifest(f.archive, strings.TrimSuffix(filepath.Base(source), servicePackageManifestSuffix))
		if err != nil {
			return err
		}
		return os.WriteFile(destination, manifest, 0o600)
	}
	f.source = source
	f.destination = destination
	return os.WriteFile(destination, f.archive, 0o600)
}

func TestServicePackageManagerEnsureDownloadsAWSArchiveWithoutNetwork(t *testing.T) {
	cacheDir := t.TempDir()
	archiveBytes := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	downloader := &fakeS3Downloader{archive: archiveBytes}

	manager := ServicePackageManager{
		CacheDir:     cacheDir,
		Version:      "0.0.66-dev-v29",
		AWS:          true,
		S3BaseURI:    "s3://example-bucket/services/",
		S3Downloader: downloader,
	}

	var progress []string
	ref, err := manager.EnsureWithProgress(context.Background(), "linux-x86_64", "", func(message string) {
		progress = append(progress, message)
	})
	if err != nil {
		t.Fatalf("EnsureWithProgress() error = %v", err)
	}
	wantFileName := "noca-controllers-linux-x86_64-v0.0.66-dev-v29.tar.gz"
	wantSource := "s3://example-bucket/services/" + wantFileName
	if downloader.source != wantSource {
		t.Fatalf("S3 source = %q, want %q", downloader.source, wantSource)
	}
	if ref.FileName != wantFileName {
		t.Fatalf("FileName = %q, want %q", ref.FileName, wantFileName)
	}
	if !containsProgressMessage(progress, "Downloading NOCA services package from S3: "+wantFileName) {
		t.Fatalf("progress = %#v, want S3 download message", progress)
	}
	got, err := os.ReadFile(ref.LocalPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !bytes.Equal(got, archiveBytes) {
		t.Fatal("cached archive contents mismatch")
	}
}

func TestServicePackageManagerAWSRequiresExplicitVersion(t *testing.T) {
	manager := ServicePackageManager{
		CacheDir:  t.TempDir(),
		AWS:       true,
		S3BaseURI: "s3://example/services",
	}

	_, err := manager.Ensure(context.Background(), "linux-x86_64", "")
	if err == nil || !strings.Contains(err.Error(), "require an explicit version") {
		t.Fatalf("Ensure() error = %v, want explicit version error", err)
	}
}

func TestServicePackageManagerAWSRejectsInvalidS3BaseURI(t *testing.T) {
	manager := ServicePackageManager{
		CacheDir:     t.TempDir(),
		Version:      "0.0.66-dev-v29",
		AWS:          true,
		S3BaseURI:    "https://example.invalid/services",
		S3Downloader: &fakeS3Downloader{},
	}

	_, err := manager.Ensure(context.Background(), "linux-x86_64", "")
	if err == nil || !strings.Contains(err.Error(), "valid s3:// URI") {
		t.Fatalf("Ensure() error = %v, want invalid S3 URI error", err)
	}
}

func publicGitHubServiceTransport(t *testing.T, version, fileName, digest string, archive []byte, requests *[]string) http.RoundTripper {
	t.Helper()
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		*requests = append(*requests, req.URL.String())
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("Authorization = %q, want no GitHub credentials", req.Header.Get("Authorization"))
		}
		switch req.URL.Path {
		case "/releases/tags/services-v0.0.66-dev-v35":
			if req.Header.Get("Accept") != "application/vnd.github+json" {
				t.Fatalf("Accept = %q", req.Header.Get("Accept"))
			}
			return jsonValueResponse(t, req, http.StatusOK, githubRelease{
				TagName:    serviceReleaseTag(version),
				Prerelease: true,
				Assets: []githubReleaseAsset{{
					Name: fileName, State: "uploaded", Digest: digest,
					BrowserDownloadURL: "https://downloads.example/" + fileName,
				}},
			}), nil
		case "/" + fileName:
			return byteResponse(req, http.StatusOK, archive), nil
		default:
			return jsonResponse(req, http.StatusNotFound, `{"message":"not found"}`), nil
		}
	})
}

func TestServicePackageManagerEnsureDownloadsGitHubReleaseAsset(t *testing.T) {
	cacheDir := t.TempDir()
	version := "0.0.66-dev-v35"
	fileName := "noca-controllers-linux-arm64-v0.0.66-dev-v35.tar.gz"
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	digest := sha256Digest(archive)
	var requests []string
	client := signedTestServiceClient(t, &http.Client{Transport: publicGitHubServiceTransport(t, version, fileName, digest, archive, &requests)})

	var progress []string
	manager := ServicePackageManager{
		CacheDir: cacheDir, ReleaseAPIURL: "https://api.github.com/releases", HTTPClient: client,
		ResolveGitHubToken: func(context.Context) (string, error) {
			t.Fatal("public release request unexpectedly looked up GitHub credentials")
			return "", nil
		},
	}
	ref, err := manager.EnsureWithProgress(context.Background(), "linux-arm64", version, func(message string) {
		progress = append(progress, message)
	})
	if err != nil {
		t.Fatalf("EnsureWithProgress() error = %v", err)
	}
	if ref.Version != version || ref.FileName != fileName {
		t.Fatalf("ref = %#v", ref)
	}
	if got, err := os.ReadFile(ref.LocalPath); err != nil || !bytes.Equal(got, archive) {
		t.Fatalf("cached archive mismatch: err=%v", err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %#v, want release metadata and asset download", requests)
	}
	for _, want := range []string{"Downloading NOCA services package from GitHub", "NOCA services package cached"} {
		if !containsProgressMessage(progress, want) {
			t.Fatalf("progress missing %q: %#v", want, progress)
		}
	}
}

func privateGitHubServiceTransport(t *testing.T, version, fileName string, archive []byte, metadataCalls, downloadCalls *int) http.RoundTripper {
	t.Helper()
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/repos/NVIDIA/NOCA/releases/tags/services-v0.0.66-dev-v35":
			*metadataCalls++
			if *metadataCalls == 1 {
				assertGitHubRequestHeader(t, req, "Authorization", "")
				return jsonResponse(req, http.StatusNotFound, `{"message":"Not Found"}`), nil
			}
			assertGitHubRequestHeader(t, req, "Authorization", "Bearer github-cli-token")
			return jsonValueResponse(t, req, http.StatusOK, githubRelease{
				TagName: serviceReleaseTag(version), Prerelease: true,
				Assets: []githubReleaseAsset{{
					Name: fileName, State: "uploaded", Digest: sha256Digest(archive),
					URL:                "https://api.github.com/repos/NVIDIA/NOCA/releases/assets/1234",
					BrowserDownloadURL: "https://example.invalid/oca-private/releases/download/services-v0.0.66-dev-v35/" + fileName,
				}},
			}), nil
		case "/repos/NVIDIA/NOCA/releases/assets/1234":
			*downloadCalls++
			assertGitHubRequestHeader(t, req, "Authorization", "Bearer github-cli-token")
			assertGitHubRequestHeader(t, req, "Accept", "application/octet-stream")
			return byteResponse(req, http.StatusOK, archive), nil
		default:
			t.Fatalf("unexpected request URL %s", req.URL)
			return nil, nil
		}
	})
}

func assertGitHubRequestHeader(t *testing.T, req *http.Request, name, expected string) {
	t.Helper()
	if got := req.Header.Get(name); got != expected {
		t.Fatalf("%s = %q, want %q", name, got, expected)
	}
}

func TestServicePackageManagerUsesGitHubCLIAuthenticationForPrivateRelease(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cacheDir := t.TempDir()
	version := "0.0.66-dev-v35"
	fileName := "noca-controllers-linux-arm64-v0.0.66-dev-v35.tar.gz"
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	metadataCalls, tokenCalls, downloadCalls := 0, 0, 0
	client := signedTestServiceClient(t, &http.Client{Transport: privateGitHubServiceTransport(t, version, fileName, archive, &metadataCalls, &downloadCalls)})
	manager := ServicePackageManager{
		CacheDir: cacheDir, HTTPClient: client,
		ResolveGitHubToken: func(context.Context) (string, error) {
			tokenCalls++
			return "github-cli-token\n", nil
		},
	}

	ref, err := manager.Ensure(context.Background(), "linux-arm64", version)
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if ref.FileName != fileName {
		t.Fatalf("FileName = %q, want %q", ref.FileName, fileName)
	}
	if metadataCalls != 2 || tokenCalls != 1 || downloadCalls != 1 {
		t.Fatalf("metadataCalls=%d tokenCalls=%d downloadCalls=%d", metadataCalls, tokenCalls, downloadCalls)
	}
}

func TestServicePackageManagerEnsureResolvesLatestGitHubReleaseIncludingPrerelease(t *testing.T) {
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	fileName := "noca-controllers-linux-x86_64-v0.0.66-dev-v35.tar.gz"
	client := signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/releases":
			if req.URL.Query().Get("per_page") != "100" || req.URL.Query().Get("page") != "1" {
				t.Fatalf("release query = %q", req.URL.RawQuery)
			}
			return jsonValueResponse(t, req, http.StatusOK, []githubRelease{
				{TagName: "services-v0.0.99", Draft: true, Assets: []githubReleaseAsset{githubAsset("ignored", "https://downloads.example/ignored", "")}},
				{TagName: "services-v0.0.66-dev-v35", Prerelease: true, Assets: []githubReleaseAsset{githubAsset(fileName, "https://downloads.example/"+fileName, sha256Digest(archive))}},
				{TagName: "services-v0.0.66", Assets: []githubReleaseAsset{githubAsset("noca-controllers-windows-v0.0.66.zip", "https://downloads.example/windows.zip", "")}},
				{TagName: "services-v0.0.64", Assets: []githubReleaseAsset{githubAsset("noca-controllers-linux-x86_64-v0.0.64.tar.gz", "https://downloads.example/old.tar.gz", "")}},
				{TagName: "services-v0.0.65", Assets: []githubReleaseAsset{githubAsset(fileName, "https://downloads.example/"+fileName, sha256Digest(archive))}},
				{TagName: "v0.0.100", Assets: []githubReleaseAsset{githubAsset("ignored", "https://downloads.example/ignored", "")}},
			}), nil
		case "/" + fileName:
			return byteResponse(req, http.StatusOK, archive), nil
		default:
			return jsonResponse(req, http.StatusNotFound, `{}`), nil
		}
	})})
	manager := ServicePackageManager{CacheDir: t.TempDir(), ReleaseAPIURL: "https://api.example/releases", HTTPClient: client}
	ref, err := manager.Ensure(context.Background(), "linux-x86_64", "latest")
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if ref.Version != "0.0.66-dev-v35" || ref.FileName != fileName {
		t.Fatalf("ref = %#v", ref)
	}
}

type githubServiceFailureCase struct {
	name     string
	release  any
	status   int
	download []byte
	digest   string
	want     string
	apiURL   string
}

func TestServicePackageManagerGitHubFailures(t *testing.T) {
	tests := []githubServiceFailureCase{
		{name: "release not found", status: http.StatusNotFound, want: "get GitHub service release"},
		{name: "malformed release JSON", status: http.StatusOK, release: json.RawMessage(`{`), want: "decode response"},
		{name: "asset missing", status: http.StatusOK, release: githubRelease{TagName: "services-v0.0.60"}, want: "does not contain asset"},
		{name: "download failure", status: http.StatusOK, download: nil, want: "status 403"},
		{name: "digest mismatch", status: http.StatusOK, download: []byte("not the expected archive"), digest: "sha256:" + strings.Repeat("0", 64), want: "SHA-256 mismatch"},
		{name: "unsupported digest", status: http.StatusOK, download: []byte("data"), digest: "sha512:abcd", want: "unsupported GitHub release asset digest"},
		{name: "invalid API URL", apiURL: "://bad", want: "service release API URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { assertGitHubServiceFailure(t, tt) })
	}
}

func assertGitHubServiceFailure(t *testing.T, tt githubServiceFailureCase) {
	t.Helper()

	archive := tt.download
	fileName := "noca-controllers-linux-x86_64-v0.0.60.tar.gz"
	client := signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/download" {
			if tt.name == "download failure" {
				return jsonResponse(req, http.StatusForbidden, `{"message":"denied"}`), nil
			}
			return byteResponse(req, http.StatusOK, archive), nil
		}
		if raw, ok := tt.release.(json.RawMessage); ok {
			return jsonResponse(req, tt.status, string(raw)), nil
		}
		release, ok := tt.release.(githubRelease)
		if !ok {
			release = githubRelease{TagName: "services-v0.0.60", Assets: []githubReleaseAsset{githubAsset(fileName, "https://downloads.example/download", tt.digest)}}
		}
		return jsonValueResponse(t, req, tt.status, release), nil
	})})
	apiURL := tt.apiURL
	if apiURL == "" {
		apiURL = "https://api.example/releases"
	}
	manager := ServicePackageManager{CacheDir: t.TempDir(), ReleaseAPIURL: apiURL, HTTPClient: client}
	_, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60")
	if err == nil || !strings.Contains(err.Error(), tt.want) {
		t.Fatalf("Ensure() error = %v, want %q", err, tt.want)
	}
}

func TestServicePackageManagerEnsureDownloadsAWSArchiveWithoutGitHub(t *testing.T) {
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	downloader := &fakeS3Downloader{archive: archive}
	manager := ServicePackageManager{
		CacheDir: t.TempDir(), Version: "0.0.66-dev-v35", AWS: true,
		S3BaseURI: "s3://example/services", S3Downloader: downloader,
		HTTPClient: signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("AWS download contacted GitHub")
			return nil, nil
		})}),
	}
	ref, err := manager.Ensure(context.Background(), "linux-arm64", "")
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if downloader.source != "s3://example/services/"+ref.FileName {
		t.Fatalf("S3 source = %q", downloader.source)
	}
}

func TestServicePackageManagerAWSValidation(t *testing.T) {
	manager := ServicePackageManager{CacheDir: t.TempDir(), AWS: true, S3BaseURI: "https://example.invalid/services"}
	if _, err := manager.Ensure(context.Background(), "linux-x86_64", "latest"); err == nil || !strings.Contains(err.Error(), "require an explicit version") {
		t.Fatalf("latest AWS error = %v", err)
	}
	if _, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60"); err == nil || !strings.Contains(err.Error(), "valid s3:// URI") {
		t.Fatalf("invalid S3 URI error = %v", err)
	}
}

func TestServicePackageManagerEnsureReusesCachedArchiveWithoutNetwork(t *testing.T) {
	cacheDir := t.TempDir()
	fileName := "noca-controllers-linux-x86_64-v0.0.60.tar.gz"
	writeTestFile(t, filepath.Join(cacheDir, fileName), mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"}))
	manager := ServicePackageManager{
		CacheDir: cacheDir,
		HTTPClient: signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("cache hit contacted GitHub")
			return nil, nil
		})}),
	}
	ref, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60")
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if ref.FileName != fileName {
		t.Fatalf("FileName = %q", ref.FileName)
	}
}

func TestServicePackageManagerEnsureHealsInvalidCacheEntry(t *testing.T) {
	cacheDir := t.TempDir()
	fileName := "noca-controllers-linux-x86_64-v0.0.60.tar.gz"
	localPath := filepath.Join(cacheDir, fileName)
	writeTestFile(t, localPath, []byte("corrupt"))
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	metadataCalls, downloadCalls := 0, 0
	manager := ServicePackageManager{CacheDir: cacheDir, ReleaseAPIURL: "https://api.example/releases", HTTPClient: signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/download" {
			downloadCalls++
			return byteResponse(req, http.StatusOK, archive), nil
		}
		metadataCalls++
		return jsonValueResponse(t, req, http.StatusOK, githubRelease{TagName: "services-v0.0.60", Assets: []githubReleaseAsset{githubAsset(fileName, "https://downloads.example/download", sha256Digest(archive))}}), nil
	})})}
	if _, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if metadataCalls != 1 || downloadCalls != 1 {
		t.Fatalf("metadataCalls=%d downloadCalls=%d", metadataCalls, downloadCalls)
	}
}

func TestServicePackageManagerEnsureSerializesColdCacheDownloads(t *testing.T) {
	cacheDir := t.TempDir()
	fileName := "noca-controllers-linux-x86_64-v0.0.60.tar.gz"
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	firstDownloadStarted := make(chan struct{})
	releaseFirstDownload := make(chan struct{})
	secondAttempted := make(chan struct{})
	secondReleasedByUnlock := make(chan struct{})
	var mu sync.Mutex
	metadataCalls, downloadCalls := 0, 0
	client := signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if req.URL.Path != "/download" {
			metadataCalls++
			return jsonValueResponse(t, req, http.StatusOK, githubRelease{TagName: "services-v0.0.60", Assets: []githubReleaseAsset{githubAsset(fileName, "https://downloads.example/download", sha256Digest(archive))}}), nil
		}
		downloadCalls++
		if downloadCalls == 1 {
			close(firstDownloadStarted)
			mu.Unlock()
			<-releaseFirstDownload
			mu.Lock()
		}
		return byteResponse(req, http.StatusOK, archive), nil
	})})
	sharedLock := &controllableArchiveLock{secondLocked: secondAttempted, secondReleasedByUnlock: secondReleasedByUnlock}
	originalNewLock := newArchiveLock
	t.Cleanup(func() { newArchiveLock = originalNewLock })
	newArchiveLock = func(string) archiveLock { return sharedLock }
	manager := ServicePackageManager{CacheDir: cacheDir, ReleaseAPIURL: "https://api.example/releases", HTTPClient: client}
	errCh := make(chan error, 2)
	go func() {
		_, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60")
		errCh <- err
	}()
	select {
	case <-firstDownloadStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first download did not start")
	}
	go func() {
		_, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60")
		errCh <- err
	}()
	select {
	case <-secondAttempted:
	case <-time.After(2 * time.Second):
		t.Fatal("second caller did not wait for cache lock")
	}
	close(releaseFirstDownload)
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("Ensure() error = %v", err)
		}
	}
	if metadataCalls != 1 || downloadCalls != 1 {
		t.Fatalf("metadataCalls=%d downloadCalls=%d, want 1 each", metadataCalls, downloadCalls)
	}
}

func TestServicePackageManagerInputValidation(t *testing.T) {
	tests := []struct {
		name, cacheDir, platform, version, want string
	}{
		{name: "missing cache", platform: "linux-x86_64", version: "0.0.60", want: "cache dir is required"},
		{name: "unsupported platform", cacheDir: t.TempDir(), platform: "darwin-arm64", version: "0.0.60", want: "unsupported service package platform"},
		{name: "unsafe version", cacheDir: t.TempDir(), platform: "linux-x86_64", version: "../secret", want: "invalid service package version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := ServicePackageManager{CacheDir: tt.cacheDir}
			_, err := manager.Ensure(context.Background(), tt.platform, tt.version)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Ensure() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestServiceArchiveFileNameSupportsPlatforms(t *testing.T) {
	for platform, want := range map[string]string{
		"linux-arm64":  "noca-controllers-linux-arm64-v0.0.66-dev-v35.tar.gz",
		"linux-x86_64": "noca-controllers-linux-x86_64-v0.0.66-dev-v35.tar.gz",
		"windows":      "noca-controllers-windows-v0.0.66-dev-v35.zip",
	} {
		got, err := serviceArchiveFileName(platform, "0.0.66-dev-v35")
		if err != nil || got != want {
			t.Fatalf("serviceArchiveFileName(%q) = %q, %v; want %q", platform, got, err, want)
		}
	}
}

func TestCompareServicePackageVersionsOrdersDevelopmentBuildsNaturally(t *testing.T) {
	for _, test := range []struct{ left, right string }{
		{left: "0.0.66-dev-v35", right: "0.0.66-dev-v9"},
		{left: "0.0.67-dev-v1", right: "0.0.66"},
		{left: "0.0.66", right: "0.0.66-dev-v35"},
	} {
		if got := compareServicePackageVersions(test.left, test.right); got <= 0 {
			t.Fatalf("compareServicePackageVersions(%q, %q) = %d, want > 0", test.left, test.right, got)
		}
	}
}

func TestServicePackageManagerEnsureTimesOutWaitingForArchiveLock(t *testing.T) {
	originalTimeout, originalNewLock := servicePackageLockAcquireTimeout, newArchiveLock
	t.Cleanup(func() { servicePackageLockAcquireTimeout, newArchiveLock = originalTimeout, originalNewLock })
	servicePackageLockAcquireTimeout = 25 * time.Millisecond
	newArchiveLock = func(string) archiveLock { return blockingArchiveLock{} }
	manager := ServicePackageManager{CacheDir: t.TempDir()}
	_, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60")
	if err == nil || !strings.Contains(err.Error(), "timed out after 25ms") {
		t.Fatalf("Ensure() error = %v", err)
	}
}

func TestServicePackageManagerEnsureDoesNotApplyLockTimeoutToDownload(t *testing.T) {
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	fileName := "noca-controllers-linux-x86_64-v0.0.60.tar.gz"
	originalTimeout := servicePackageLockAcquireTimeout
	t.Cleanup(func() { servicePackageLockAcquireTimeout = originalTimeout })
	servicePackageLockAcquireTimeout = 25 * time.Millisecond
	manager := ServicePackageManager{CacheDir: t.TempDir(), ReleaseAPIURL: "https://api.example/releases", HTTPClient: signedTestServiceClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/download" {
			time.Sleep(75 * time.Millisecond)
			return byteResponse(req, http.StatusOK, archive), nil
		}
		return jsonValueResponse(t, req, http.StatusOK, githubRelease{TagName: "services-v0.0.60", Assets: []githubReleaseAsset{githubAsset(fileName, "https://downloads.example/download", sha256Digest(archive))}}), nil
	})})}
	if _, err := manager.Ensure(context.Background(), "linux-x86_64", "0.0.60"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
}

func TestFinalizeCachedArchive(t *testing.T) {
	t.Run("reuses winner", func(t *testing.T) {
		dir := t.TempDir()
		tmpPath, localPath := filepath.Join(dir, "archive.tmp"), filepath.Join(dir, "archive.tar.gz")
		writeTestFile(t, tmpPath, []byte("temp"))
		winner := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
		writeTestFile(t, localPath, winner)
		originalRename := renameCachedArchive
		t.Cleanup(func() { renameCachedArchive = originalRename })
		renameCachedArchive = func(string, string) error { return os.ErrExist }
		if err := finalizeCachedArchive(tmpPath, localPath); err != nil {
			t.Fatalf("finalizeCachedArchive() error = %v", err)
		}
		if got, _ := os.ReadFile(localPath); !bytes.Equal(got, winner) {
			t.Fatal("winner archive changed")
		}
	})

	t.Run("returns rename error", func(t *testing.T) {
		dir := t.TempDir()
		tmpPath, localPath := filepath.Join(dir, "archive.tmp"), filepath.Join(dir, "archive.tar.gz")
		writeTestFile(t, tmpPath, []byte("temp"))
		originalRename := renameCachedArchive
		t.Cleanup(func() { renameCachedArchive = originalRename })
		renameCachedArchive = func(string, string) error { return errors.New("permission denied") }
		if err := finalizeCachedArchive(tmpPath, localPath); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("finalizeCachedArchive() error = %v", err)
		}
	})
}

func TestServicePackageManagerHTTPClientDefaultsTimeout(t *testing.T) {
	client := ServicePackageManager{}.httpClient()
	if client == http.DefaultClient || client.Timeout != ServicePackageHTTPTimeout {
		t.Fatalf("httpClient() = %#v, want fresh client with timeout %s", client, ServicePackageHTTPTimeout)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    req,
	}
}

func byteResponse(req *http.Request, status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Header:     make(http.Header),
		Request:    req,
	}
}

func containsProgressMessage(messages []string, prefix string) bool {
	for _, message := range messages {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	return false
}

func jsonValueResponse(t *testing.T, req *http.Request, status int, value any) *http.Response {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return byteResponse(req, status, data)
}

func githubAsset(name, downloadURL, digest string) githubReleaseAsset {
	return githubReleaseAsset{Name: name, State: "uploaded", BrowserDownloadURL: downloadURL, Digest: digest}
}

func sha256Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(filepath.Base(path), "noca-controllers-") {
		writeTestServiceManifest(t, path)
	}
}

func mustTarGzArchiveBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	trustTestServiceSigningKey(t)
	if _, ok := files[serviceTransportManifestName]; !ok {
		files = cloneArchiveFiles(files)
		files[serviceTransportManifestName] = `{"version":1,"services":{"computer_use":"https","browser_use":"https","terminal_use":"https"}}`
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}); err != nil {
			t.Fatalf("WriteHeader() error = %v", err)
		}
		if _, err := io.WriteString(tw, content); err != nil {
			t.Fatalf("WriteString() error = %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar.Close() error = %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}
	return buf.Bytes()
}

func mustZipArchiveBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	trustTestServiceSigningKey(t)
	if _, ok := files[serviceTransportManifestName]; !ok {
		files = cloneArchiveFiles(files)
		files[serviceTransportManifestName] = `{"version":1,"services":{"computer_use":"https","browser_use":"https","terminal_use":"https"}}`
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatalf("WriteString() error = %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close() error = %v", err)
	}
	return buf.Bytes()
}

func cloneArchiveFiles(files map[string]string) map[string]string {
	cloned := make(map[string]string, len(files)+1)
	for name, contents := range files {
		cloned[name] = contents
	}
	return cloned
}

type controllableArchiveLock struct {
	mu                     sync.Mutex
	attempts               int
	secondLocked           chan struct{}
	secondReleasedByUnlock chan struct{}
	onceSecond             sync.Once
	onceUnlock             sync.Once
}

func (l *controllableArchiveLock) TryLockContext(ctx context.Context, _ time.Duration) (bool, error) {
	l.mu.Lock()
	l.attempts++
	attempt := l.attempts
	l.mu.Unlock()

	if attempt == 1 {
		return true, nil
	}

	l.onceSecond.Do(func() {
		if l.secondLocked != nil {
			close(l.secondLocked)
		}
	})

	select {
	case <-l.secondReleasedByUnlock:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (l *controllableArchiveLock) Unlock() error {
	l.onceUnlock.Do(func() {
		if l.secondReleasedByUnlock != nil {
			close(l.secondReleasedByUnlock)
		}
	})
	return nil
}

type blockingArchiveLock struct{}

func (blockingArchiveLock) TryLockContext(ctx context.Context, _ time.Duration) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

func (blockingArchiveLock) Unlock() error {
	return nil
}
