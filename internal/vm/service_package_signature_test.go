// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/security"
	"golang.org/x/crypto/ssh"
)

// This deterministic key is only for synthetic test packages. It is not a release key.
func testServiceSigningPrivateKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x42}, ed25519.SeedSize))
}

func trustTestServiceSigningKey(t *testing.T) {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(testServiceSigningPrivateKey().Public())
	if err != nil {
		t.Fatal(err)
	}
	key := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	original := servicePackageSigningKey
	servicePackageSigningKey = func() string { return key }
	t.Cleanup(func() { servicePackageSigningKey = original })
}

func signedTestManifest(archive []byte, name string) ([]byte, error) {
	identity := strings.TrimPrefix(name, "noca-controllers-")
	platform, version, ok := strings.Cut(identity, "-v")
	if !ok {
		return nil, errors.New("test archive name has no version")
	}
	version = strings.TrimSuffix(strings.TrimSuffix(version, ".tar.gz"), ".zip")
	osName, arch, mediaType, err := serviceSigningTarget(platform)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(archive)
	payload := map[string]any{
		"schema_version": 1,
		"artifact": map[string]any{
			"name": name, "sha256": hex.EncodeToString(digest[:]), "size": len(archive),
			"version": version, "platform": osName, "architecture": arch, "media_type": mediaType,
		},
		"build": map[string]any{
			"system": "github-actions", "project_id": "1", "project_path": "NVIDIA/NOCA",
			"source_commit": strings.Repeat("a", 40), "source_ref": "v" + version,
			"pipeline_id": "1", "pipeline_url": "https://example.invalid/pipelines/1",
			"job_id": "2", "job_url": "https://example.invalid/jobs/2",
		},
	}
	return signTestServicePayload(payload)
}

func signTestServicePayload(payload any) ([]byte, error) {
	key := testServiceSigningPrivateKey()
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(der)
	header, err := json.Marshal(map[string]string{"alg": "EdDSA", "kid": "sha256:" + hex.EncodeToString(digest[:]), "typ": "noca-service-package-manifest+jws"})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	envelope := signedServicePackageEnvelope{Protected: base64.RawURLEncoding.EncodeToString(header), Payload: base64.RawURLEncoding.EncodeToString(body)}
	envelope.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(envelope.Protected+"."+envelope.Payload)))
	return json.Marshal(envelope)
}

// GitHub download tests retain their request counters and authentication
// assertions; this wrapper adds companion assets and signs the test archives.
func signedTestServiceClient(t *testing.T, client *http.Client) *http.Client {
	t.Helper()
	trustTestServiceSigningKey(t)
	clone := *client
	var archive []byte
	clone.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.Path, "/__test_manifest/") {
			name := strings.TrimSuffix(filepath.Base(req.URL.Path), servicePackageManifestSuffix)
			manifest, err := signedTestManifest(archive, name)
			if err != nil {
				return nil, err
			}
			return byteResponse(req, http.StatusOK, manifest), nil
		}
		response, err := client.Transport.RoundTrip(req)
		if err != nil || response.StatusCode != http.StatusOK {
			return response, err
		}
		data, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			return nil, err
		}
		if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) || bytes.HasPrefix(data, []byte("PK")) {
			archive = data
		}
		response.Body = io.NopCloser(bytes.NewReader(addTestGitHubManifestAssets(data)))
		return response, nil
	})
	return &clone
}

// The imported GitHub transport tests retain their request counters and auth
// assertions. Supply signed companion assets without bypassing verification.
func addTestGitHubManifestAssets(data []byte) []byte {
	var release githubRelease
	if json.Unmarshal(data, &release) == nil && release.TagName != "" {
		addTestGitHubReleaseManifests(&release)
		updated, _ := json.Marshal(release)
		return updated
	}
	var releases []githubRelease
	if json.Unmarshal(data, &releases) == nil {
		for i := range releases {
			addTestGitHubReleaseManifests(&releases[i])
		}
		updated, _ := json.Marshal(releases)
		return updated
	}
	return data
}

func addTestGitHubReleaseManifests(release *githubRelease) {
	for _, asset := range release.Assets {
		if !strings.HasPrefix(asset.Name, "noca-controllers-") || strings.HasSuffix(asset.Name, servicePackageManifestSuffix) {
			continue
		}
		name := asset.Name + servicePackageManifestSuffix
		if _, exists := findGitHubReleaseAsset(*release, name); !exists {
			release.Assets = append(release.Assets, githubAsset(name, "https://downloads.example/__test_manifest/"+name, ""))
		}
	}
}

func writeTestServiceManifest(t *testing.T, path string) {
	t.Helper()
	trustTestServiceSigningKey(t)
	archive, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := signedTestManifest(archive, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+servicePackageManifestSuffix, manifest, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Launcher tests use an injected verifier so they do not depend on local files.
// Signature enforcement is tested separately with the default real verifier.
func fixtureServicePackageVerifier(context.Context, ServicePackageRef) error {
	return nil
}

func TestPinnedServicePackageKeyIsEd25519(t *testing.T) {
	original := servicePackageSigningKey
	servicePackageSigningKey = func() string { return security.ServicePackagePublicKey }
	t.Cleanup(func() { servicePackageSigningKey = original })
	key, keyID, err := trustedServicePackageKey()
	if err != nil || len(key) != ed25519.PublicKeySize || !strings.HasPrefix(keyID, "sha256:") {
		t.Fatalf("pinned signing key: %s, %v", keyID, err)
	}
}

func signedTestServiceRef(t *testing.T, platform, version string) ServicePackageRef {
	t.Helper()
	name, err := serviceArchiveFileName(platform, version)
	if err != nil {
		t.Fatal(err)
	}
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	if platform == "windows" {
		archive = mustZipArchiveBytes(t, map[string]string{"run_executables.bat": "@echo off\r\n"})
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestServiceManifest(t, path)
	return ServicePackageRef{Platform: platform, Version: version, FileName: name, LocalPath: path}
}

func TestVerifySignedServicePackagesForEveryTarget(t *testing.T) {
	for _, platform := range []string{"linux-x86_64", "linux-arm64", "windows", "macos-arm64", "macos-x86_64"} {
		t.Run(platform, func(t *testing.T) {
			ref := signedTestServiceRef(t, platform, "0.0.66-dev-v42")
			if err := verifyCachedServicePackage(context.Background(), ref); err != nil {
				t.Fatal(err)
			}
			ref.Version = "v" + ref.Version
			if err := verifyCachedServicePackage(context.Background(), ref); err != nil {
				t.Fatalf("v-prefixed version: %v", err)
			}
		})
	}
}

func TestVerifySignedServicePackageRejectsTampering(t *testing.T) {
	for _, kind := range []string{"archive", "manifest", "missing", "wrong key", "wrong version", "wrong platform", "wrong filename", "oversized", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			ref := signedTestServiceRef(t, "linux-x86_64", "1.2.3")
			mutateSignedServiceFixture(t, kind, &ref)
			if err := verifyCachedServicePackage(context.Background(), ref); err == nil {
				t.Fatal("accepted an invalid signed package")
			}
		})
	}
}

func mutateSignedServiceFixture(t *testing.T, kind string, ref *ServicePackageRef) {
	t.Helper()
	manifest := ref.LocalPath + servicePackageManifestSuffix
	switch kind {
	case "archive":
		mutateServiceArchive(t, ref.LocalPath)
	case "manifest":
		mutateServiceSignature(t, manifest)
	case "missing":
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}
	case "wrong key":
		servicePackageSigningKey = func() string { return security.ServicePackagePublicKey }
	case "wrong version":
		ref.Version = "1.2.4"
	case "wrong platform":
		ref.Platform = "linux-arm64"
	case "wrong filename":
		ref.FileName = "other.tar.gz"
	case "oversized":
		if err := os.WriteFile(manifest, bytes.Repeat([]byte{' '}, maxServicePackageManifestBytes+1), 0o600); err != nil {
			t.Fatal(err)
		}
	case "symlink":
		if err := os.Rename(manifest, manifest+".target"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(manifest+".target", manifest); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown fixture mutation %s", kind)
	}
}

func mutateServiceArchive(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1 // Same size, different digest.
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mutateServiceSignature(t *testing.T, path string) {
	t.Helper()
	var envelope signedServicePackageEnvelope
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	envelope.Signature = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	data, err = json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInstallerRejectsChangedCacheBeforeUploadOrExecution(t *testing.T) {
	ref := signedTestServiceRef(t, "linux-x86_64", "1.2.3")
	// A change between Ensure and Install must not reach a target host.
	mutateSignedServiceFixture(t, "archive", &ref)
	installer := RemoteServiceInstaller{
		LockServices: noOpServiceLock,
		Dial: func(context.Context, string, string, *ssh.ClientConfig) (sshClient, error) {
			return &fakeSSHClient{}, nil
		},
		UploadArchive: func(context.Context, sshClient, string, string) error {
			t.Fatal("invalid package uploaded")
			return nil
		},
		RunCommand: func(context.Context, sshClient, string) (string, error) {
			t.Fatal("command executed for invalid package")
			return "", nil
		},
	}
	err := installer.Install(context.Background(), InstallOptions{Connection: SSHConnectionInfo{Host: "example.invalid", Port: 22, Username: "ubuntu", Password: "test"}, Package: ref, ServiceAuthToken: "test", ServiceTLS: testServiceTLSMaterial()})
	if err == nil || !strings.Contains(err.Error(), "before deployment") {
		t.Fatalf("Install = %v, want signature enforcement", err)
	}
}

func TestServiceVerificationRespectsCancellation(t *testing.T) {
	ref := signedTestServiceRef(t, "linux-x86_64", "1.2.3")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancel()
	if err := verifyCachedServicePackage(ctx, ref); !errors.Is(err, context.Canceled) {
		t.Fatalf("verification cancellation = %v", err)
	}
}

func TestServiceManifestProducedByPythonSigner(t *testing.T) {
	// Generated by controllers/scripts/service_package_manifest.py create
	// with testServiceSigningPrivateKey. No Python runtime is needed for this test.
	trustTestServiceSigningKey(t)
	name := "noca-controllers-linux-x86_64-v1.2.3.tar.gz"
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("synthetic service archive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := ServicePackageRef{Platform: "linux-x86_64", Version: "1.2.3", FileName: name}
	if err := verifySignedServicePackage(context.Background(), ref, path, "testdata/service-package-producer.manifest.json"); err != nil {
		t.Fatal(err)
	}
}

func TestSignedServiceBuildDoesNotRequireASpecificCIProvider(t *testing.T) {
	ref := signedTestServiceRef(t, "linux-x86_64", "1.2.3")
	data, err := os.ReadFile(ref.LocalPath + servicePackageManifestSuffix)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := verifyServicePackageEnvelope(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, system := range []string{"github-actions", "release-builder"} {
		payload.Build.System = system
		if err := validateSignedServiceBuild(payload); err != nil {
			t.Fatalf("build provider %q: %v", system, err)
		}
	}
	payload.Build.System = " "
	if err := validateSignedServiceBuild(payload); err == nil {
		t.Fatal("accepted missing build provider")
	}
	payload.Build.System = "github-actions"
	for _, tc := range []struct {
		ref   string
		valid bool
	}{
		{"v1.2.3", true},
		{"services-v1.2.3", true},
		{"v1.2.4", false},
		{"services-v1.2.4", false},
		{"services-v1.2.3-extra", false},
		{"cli-v1.2.3", false},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			payload.Build.SourceRef = tc.ref
			if err := validateSignedServiceBuild(payload); (err == nil) != tc.valid {
				t.Fatalf("source ref %q: error = %v, want valid = %v", tc.ref, err, tc.valid)
			}
		})
	}
}

type serviceS3DownloadFunc func(context.Context, string, string) error

func (f serviceS3DownloadFunc) Download(ctx context.Context, source, destination string) error {
	return f(ctx, source, destination)
}

func TestServiceDownloadsRequireSignedManifestBeforeCaching(t *testing.T) {
	for _, backend := range []string{"github", "s3"} {
		for _, outcome := range []string{"valid", "missing manifest", "tampered archive", "tampered manifest"} {
			t.Run(backend+"/"+outcome, func(t *testing.T) {
				assertServiceDownloadOutcome(t, backend, outcome)
			})
		}
	}
}

func assertServiceDownloadOutcome(t *testing.T, backend, outcome string) {
	t.Helper()
	name := "noca-controllers-linux-x86_64-v1.2.3.tar.gz"
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	manifest, err := signedTestManifest(archive, name)
	if err != nil {
		t.Fatal(err)
	}
	if outcome == "tampered archive" {
		archive[0] ^= 1
	}
	if outcome == "tampered manifest" {
		manifest = []byte(`{"protected":"bad","payload":"bad","signature":"bad"}`)
	}
	manager, requests := serviceDownloadTestManager(t, backend, name, archive, manifest, outcome == "missing manifest")
	ref, err := manager.Ensure(context.Background(), "linux-x86_64", "v1.2.3")
	if outcome == "valid" {
		if err != nil {
			t.Fatal(err)
		}
		assertVerifiedServiceCache(t, ref)
	} else {
		if err == nil {
			t.Fatal("accepted unsigned or tampered download")
		}
		assertServicePairAbsent(t, filepath.Join(manager.CacheDir, name))
	}
	for _, path := range []string{name, name + servicePackageManifestSuffix} {
		if !containsString(*requests, path) {
			t.Fatalf("missing request for %s: %v", path, *requests)
		}
	}
	staging, err := filepath.Glob(filepath.Join(manager.CacheDir, ".service-package-*"))
	if err != nil || len(staging) != 0 {
		t.Fatalf("verification staging files retained: %v, %v", staging, err)
	}
}

func serviceDownloadTestManager(t *testing.T, backend, name string, archive, manifest []byte, missingManifest bool) (ServicePackageManager, *[]string) {
	t.Helper()
	requests := []string{}
	content := func(fileName string) ([]byte, error) {
		requests = append(requests, fileName)
		if fileName == name {
			return archive, nil
		}
		if fileName == name+servicePackageManifestSuffix && !missingManifest {
			return manifest, nil
		}
		return nil, os.ErrNotExist
	}
	manager := ServicePackageManager{CacheDir: t.TempDir(), ReleaseAPIURL: "https://example.invalid/releases"}
	if backend == "s3" {
		manager.AWS = true
		manager.S3BaseURI = "s3://example/services"
		manager.S3Downloader = serviceS3DownloadFunc(func(_ context.Context, source, destination string) error {
			data, err := content(filepath.Base(source))
			if err != nil {
				return err
			}
			return os.WriteFile(destination, data, 0o600)
		})
	} else {
		manager.HTTPClient = serviceSigningTestHTTPClient(t, name, content)
	}
	return manager, &requests
}

func serviceSigningTestHTTPClient(t *testing.T, name string, content func(string) ([]byte, error)) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/releases/tags/") {
			return jsonValueResponse(t, req, http.StatusOK, githubRelease{TagName: "services-v1.2.3",
				Assets: []githubReleaseAsset{
					githubAsset(name, "https://example.invalid/"+name, ""),
					githubAsset(name+servicePackageManifestSuffix, "https://example.invalid/"+name+servicePackageManifestSuffix, ""),
				}}), nil
		}
		if req.Header.Get("Authorization") != "" {
			t.Error("public download sent credentials")
		}
		data, err := content(filepath.Base(req.URL.Path))
		if err != nil {
			return byteResponse(req, http.StatusNotFound, nil), nil
		}
		return byteResponse(req, http.StatusOK, data), nil
	})}
}

func assertVerifiedServiceCache(t *testing.T, ref ServicePackageRef) {
	t.Helper()
	if err := verifyCachedServicePackage(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{ref.LocalPath, ref.LocalPath + servicePackageManifestSuffix} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("cache permissions = %o", info.Mode().Perm())
		}
	}
}

func assertServicePairAbsent(t *testing.T, path string) {
	t.Helper()
	for _, entry := range []string{path, path + servicePackageManifestSuffix} {
		if _, err := os.Lstat(entry); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid service cache entry retained: %s (%v)", entry, err)
		}
	}
}

func TestTamperedServiceCacheIsDiscardedAndNeverReturned(t *testing.T) {
	ref := signedTestServiceRef(t, "linux-x86_64", "1.2.3")
	mutateServiceArchive(t, ref.LocalPath)
	manager := ServicePackageManager{CacheDir: filepath.Dir(ref.LocalPath), Version: ref.Version,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("test download disabled")
		})}}
	if _, err := manager.Ensure(context.Background(), ref.Platform, ref.Version); err == nil {
		t.Fatal("accepted tampered cache")
	}
	assertServicePairAbsent(t, ref.LocalPath)
}

func TestCanceledVerificationDoesNotDeleteValidCache(t *testing.T) {
	ref := signedTestServiceRef(t, "linux-x86_64", "1.2.3")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancel()
	manager := ServicePackageManager{CacheDir: filepath.Dir(ref.LocalPath)}
	if _, err := manager.Ensure(ctx, ref.Platform, ref.Version); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ensure cancellation: %v", err)
	}
	assertVerifiedServiceCache(t, ref)
}
