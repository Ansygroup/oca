// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func signedGitHubReleaseFixture(t *testing.T, platform, version string) (githubRelease, []byte, []byte) {
	t.Helper()
	archive := mustTarGzArchiveBytes(t, map[string]string{"run_executables.sh": "#!/bin/sh\n"})
	if platform == "windows" {
		archive = mustZipArchiveBytes(t, map[string]string{"run_executables.bat": "@echo off\r\n"})
	}
	name, err := serviceArchiveFileName(platform, version)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := signedTestManifest(archive, name)
	if err != nil {
		t.Fatal(err)
	}
	assetURL := "https://api.github.com/repos/NVIDIA/NOCA/releases/assets/"
	return githubRelease{TagName: serviceReleaseTag(version), Assets: []githubReleaseAsset{
		{Name: name, State: "uploaded", URL: assetURL + name, Digest: sha256Digest(archive)},
		{Name: name + servicePackageManifestSuffix, State: "uploaded", URL: assetURL + name + servicePackageManifestSuffix, Digest: sha256Digest(manifest)},
	}}, archive, manifest
}

func signedGitHubFixtureClient(t *testing.T, release githubRelease, archive, manifest []byte) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assertGitHubRequestHeader(t, req, "Authorization", "")
		if strings.Contains(req.URL.Path, "/releases/tags/") {
			assertGitHubRequestHeader(t, req, "Accept", "application/vnd.github+json")
			return jsonValueResponse(t, req, http.StatusOK, release), nil
		}
		assertGitHubRequestHeader(t, req, "Accept", "application/octet-stream")
		if strings.HasSuffix(req.URL.Path, servicePackageManifestSuffix) {
			return byteResponse(req, http.StatusOK, manifest), nil
		}
		return byteResponse(req, http.StatusOK, archive), nil
	})}
}

func TestGitHubSignedDownloadsPreserveEveryPlatformAndVersionNormalization(t *testing.T) {
	for _, platform := range []string{"linux-arm64", "linux-x86_64", "macos-arm64", "macos-x86_64", "windows"} {
		for _, prefix := range []string{"", "v"} {
			t.Run(platform+"/"+prefix, func(t *testing.T) {
				release, archive, manifest := signedGitHubReleaseFixture(t, platform, "1.2.3-dev-v20")
				manager := ServicePackageManager{CacheDir: t.TempDir(), HTTPClient: signedGitHubFixtureClient(t, release, archive, manifest)}
				ref, err := manager.Ensure(t.Context(), platform, prefix+"1.2.3-dev-v20")
				if err != nil {
					t.Fatal(err)
				}
				if ref.Version != "1.2.3-dev-v20" || ref.FileName != release.Assets[0].Name {
					t.Fatalf("resolved package = %+v", ref)
				}
				assertVerifiedServiceCache(t, ref)
			})
		}
	}
}

func TestGitHubReleaseRequiresManifestAssetBeforeDownloadingArchive(t *testing.T) {
	release, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "1.2.3")
	release.Assets = release.Assets[:1]
	manager := ServicePackageManager{CacheDir: t.TempDir(), HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if !strings.Contains(req.URL.Path, "/releases/tags/") {
			t.Fatal("downloaded an archive without its required manifest asset")
		}
		return jsonValueResponse(t, req, http.StatusOK, release), nil
	})}}
	_, err := manager.Ensure(t.Context(), "linux-arm64", "1.2.3")
	if err == nil || !strings.Contains(err.Error(), "required signed manifest") {
		t.Fatalf("Ensure error = %v", err)
	}
	assertServicePairAbsent(t, filepath.Join(manager.CacheDir, release.Assets[0].Name))
}

func TestGitHubServiceReleaseRequiresExactControllerPrefix(t *testing.T) {
	for _, prefix := range []string{"other-controllers-", "other-services-", "noca-services-", "other-noca-controllers-"} {
		release, _, _ := signedGitHubReleaseFixture(t, "windows", "1.2.3")
		for i := range release.Assets {
			release.Assets[i].Name = strings.Replace(release.Assets[i].Name, "noca-controllers-", prefix, 1)
		}
		if _, ok := githubServiceReleaseForPlatform(release, "windows"); ok {
			t.Errorf("unexpected archive prefix %q matched the controller package lookup", prefix)
		}
	}
}

func TestGitHubVersionFallsBackToCLIReleaseOnlyWhenServiceTagIsMissing(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			release, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "1.2.3")
			release.TagName = "v1.2.3"
			var paths []string
			client := &githubReleaseClient{tokenLookupAttempted: true, manager: ServicePackageManager{
				HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					paths = append(paths, req.URL.Path)
					if strings.HasSuffix(req.URL.Path, "/services-v1.2.3") {
						return jsonResponse(req, status, `{"message":"unavailable"}`), nil
					}
					return jsonValueResponse(t, req, http.StatusOK, release), nil
				})},
			}}
			got, err := client.resolveVersionRelease(t.Context(), "1.2.3")
			if status == http.StatusNotFound {
				if err != nil || got.TagName != "v1.2.3" || len(paths) != 2 || !strings.HasSuffix(paths[1], "/v1.2.3") {
					t.Fatalf("fallback = %+v, %v; requests %v", got, err, paths)
				}
			} else if err == nil || len(paths) != 1 {
				t.Fatalf("must not fall back after HTTP %d: %v, requests %v", status, err, paths)
			}
		})
	}
}

func TestGitHubVersionRejectsDraftOrMismatchedTagWithoutFallback(t *testing.T) {
	for _, release := range []githubRelease{
		{TagName: "services-v1.2.3", Draft: true}, {TagName: "v1.2.3"},
	} {
		calls := 0
		client := &githubReleaseClient{manager: ServicePackageManager{HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			return jsonValueResponse(t, req, http.StatusOK, release), nil
		})}}}
		if _, err := client.resolveVersionRelease(t.Context(), "1.2.3"); err == nil || calls != 1 {
			t.Fatalf("release %+v: error %v, requests %d", release, err, calls)
		}
	}
}

func TestGitHubLatestIncludesCLIReleasesWithSignedControllerAssets(t *testing.T) {
	older, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "1.2.3")
	newer, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "1.2.4")
	newer.TagName = "v1.2.4"
	unsigned, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "1.2.5")
	unsigned.TagName, unsigned.Assets = "v1.2.5", unsigned.Assets[:1]
	client := &githubReleaseClient{manager: ServicePackageManager{HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonValueResponse(t, req, http.StatusOK, []githubRelease{unsigned, newer, older}), nil
	})}}}
	version, release, err := client.resolveLatestVersion(t.Context(), "linux-arm64")
	if err != nil || version != "1.2.4" || release.TagName != "v1.2.4" {
		t.Fatalf("latest = %q, %+v, %v", version, release, err)
	}
}

func TestGitHubLatestPaginatesAndSkipsUnsignedDraftAndOtherPlatformReleases(t *testing.T) {
	draft, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "9.0.0")
	draft.Draft = true
	unsigned, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", "8.0.0")
	unsigned.Assets = unsigned.Assets[:1]
	other, _, _ := signedGitHubReleaseFixture(t, "windows", "7.0.0")
	first := make([]githubRelease, 100)
	first[0], first[1], first[2] = draft, unsigned, other
	var second []githubRelease
	for _, version := range []string{"1.2.3-dev-v9", "1.2.3-dev-v10", "1.2.2"} {
		release, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", version)
		second = append(second, release)
	}
	var pages []string
	client := &githubReleaseClient{manager: ServicePackageManager{HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assertGitHubRequestHeader(t, req, "Authorization", "")
		pages = append(pages, req.URL.Query().Get("page"))
		if req.URL.Query().Get("page") == "1" {
			return jsonValueResponse(t, req, http.StatusOK, first), nil
		}
		return jsonValueResponse(t, req, http.StatusOK, second), nil
	})}}}
	version, release, err := client.resolveLatestVersion(t.Context(), "linux-arm64")
	if err != nil || version != "1.2.3-dev-v10" || release.TagName != "services-v1.2.3-dev-v10" {
		t.Fatalf("latest = %q, %+v, %v", version, release, err)
	}
	if strings.Join(pages, ",") != "1,2" {
		t.Fatalf("pagination = %v", pages)
	}
}

func TestCompareServicePackageVersionsOrdersDottedPrereleases(t *testing.T) {
	for _, pair := range []struct{ lower, higher string }{
		{"1.2.3-rc.2", "1.2.3-rc.10"},
		{"1.2.3-rc.1.2", "1.2.3-rc.1.10"},
		{"1.2.3-alpha", "1.2.3-alpha.1"},
		{"1.2.3-alpha.9", "1.2.3-alpha.beta"},
		{"1.2.3-alpha.10", "1.2.3-alpha.v1"},
		{"1.2.3-rc.9", "1.2.3-rc.18446744073709551616"},
		{"1.2.3-rc.1", "1.2.3-rc-alpha"},
		{"1.2.3-rc.10", "1.2.3"},
		{"1.2.3-dev-v9", "1.2.3-dev-v10"},
	} {
		t.Run(pair.lower+"<"+pair.higher, func(t *testing.T) {
			if got := compareServicePackageVersions(pair.lower, pair.higher); got >= 0 {
				t.Fatalf("forward comparison = %d, want < 0", got)
			}
			if got := compareServicePackageVersions(pair.higher, pair.lower); got <= 0 {
				t.Fatalf("reverse comparison = %d, want > 0", got)
			}
			if got := compareServicePackageVersions(pair.lower, pair.lower); got != 0 {
				t.Fatalf("equal comparison = %d, want 0", got)
			}
		})
	}
}

func TestGitHubLatestSelectsNumericallyHighestDottedPrerelease(t *testing.T) {
	var releases []githubRelease
	for _, version := range []string{"1.2.3-rc.2", "1.2.3-rc.10", "1.2.3-rc.1"} {
		release, _, _ := signedGitHubReleaseFixture(t, "linux-arm64", version)
		releases = append(releases, release)
	}
	client := &githubReleaseClient{manager: ServicePackageManager{HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonValueResponse(t, req, http.StatusOK, releases), nil
	})}}}
	version, release, err := client.resolveLatestVersion(t.Context(), "linux-arm64")
	if err != nil || version != "1.2.3-rc.10" || release.TagName != "services-v1.2.3-rc.10" {
		t.Fatalf("latest = %q, %+v, %v", version, release, err)
	}
}

func TestGitHubCredentialSourcesUseEnvironmentBeforeCLI(t *testing.T) {
	for _, tc := range []struct{ name, ghToken, githubToken, want string }{
		{"GH_TOKEN wins", "gh-token", "github-token", "gh-token"},
		{"GITHUB_TOKEN fallback", "", "github-token", "github-token"},
		{"CLI fallback", "", "", "cli-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GH_TOKEN", tc.ghToken)
			t.Setenv("GITHUB_TOKEN", tc.githubToken)
			calls := 0
			client := &githubReleaseClient{manager: ServicePackageManager{ResolveGitHubToken: func(context.Context) (string, error) {
				calls++
				return "cli-token\n", nil
			}}}
			if token := client.resolveToken(t.Context()); token != tc.want {
				t.Fatalf("token = %q, want %q", token, tc.want)
			}
			if tc.want != "cli-token" && calls != 0 {
				t.Fatal("queried CLI despite environment credential")
			}
			_ = client.resolveToken(t.Context())
			if calls > 1 {
				t.Fatal("repeated credential lookup")
			}
		})
	}
}

func TestGitHubAuthenticationFailureRetriesOnlyOnce(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		calls, lookups := 0, 0
		client := &githubReleaseClient{manager: ServicePackageManager{
			ResolveGitHubToken: func(context.Context) (string, error) { lookups++; return "retry-token", nil },
			HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				return jsonResponse(req, status, `{"message":"denied"}`), nil
			})},
		}}
		response, err := client.doRequest(t.Context(), DefaultServiceReleaseAPIURL, "application/vnd.github+json")
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if calls != 2 || lookups != 1 {
			t.Fatalf("status %d: requests=%d lookups=%d", status, calls, lookups)
		}
	}
}

func TestGitHubRedirectsDoNotLeakCredentialsOutsideTrustedHTTPSOrigins(t *testing.T) {
	for _, destination := range []string{
		"https://objects.githubusercontent.com/asset", "https://sub.api.github.com/asset",
		"https://api.github.com.evil.example/asset", "http://api.github.com/asset", "https://api.github.com:8443/asset",
	} {
		t.Run(destination, func(t *testing.T) {
			client := &githubReleaseClient{token: "private-token", manager: ServicePackageManager{HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == DefaultServiceReleaseAPIURL {
					assertGitHubRequestHeader(t, req, "Authorization", "Bearer private-token")
					response := byteResponse(req, http.StatusFound, nil)
					response.Header.Set("Location", destination)
					return response, nil
				}
				assertGitHubRequestHeader(t, req, "Authorization", "")
				return byteResponse(req, http.StatusOK, nil), nil
			})}}}
			response, err := client.doRequest(t.Context(), DefaultServiceReleaseAPIURL, "application/octet-stream")
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
		})
	}
}

func TestGitHubDownloadBoundsSignedManifestBeforeCaching(t *testing.T) {
	release, archive, _ := signedGitHubReleaseFixture(t, "linux-arm64", "1.2.3")
	release.Assets[1].Digest = ""
	manifest := []byte(strings.Repeat("x", maxServicePackageManifestBytes+1))
	manager := ServicePackageManager{CacheDir: t.TempDir(), HTTPClient: signedGitHubFixtureClient(t, release, archive, manifest)}
	_, err := manager.Ensure(t.Context(), "linux-arm64", "1.2.3")
	if err == nil || !strings.Contains(err.Error(), "exceeds size limit") {
		t.Fatalf("oversized manifest error = %v", err)
	}
	assertServicePairAbsent(t, filepath.Join(manager.CacheDir, release.Assets[0].Name))
}

func TestGitHubCredentialLookupFailureKeepsAnonymousErrorActionable(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	client := &githubReleaseClient{manager: ServicePackageManager{
		ResolveGitHubToken: func(context.Context) (string, error) { return "", errors.New("not signed in") },
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return jsonResponse(req, http.StatusNotFound, `{"message":"not found"}`), nil
		})},
	}}
	if err := client.fetchGitHubJSON(t.Context(), DefaultServiceReleaseAPIURL, "list releases", new([]githubRelease)); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("authentication hint = %v", err)
	}
}
