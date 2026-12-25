// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"ansy/oca/internal/systemcmd"
)

type githubRelease struct {
	TagName    string               `json:"tag_name"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	State              string `json:"state"`
	Digest             string `json:"digest"`
	URL                string `json:"url"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubServiceRelease struct {
	version string
	release githubRelease
}

type githubReleaseClient struct {
	manager              ServicePackageManager
	token                string
	tokenLookupAttempted bool
}

func (c *githubReleaseClient) resolveLatestVersion(ctx context.Context, platform string) (string, githubRelease, error) {
	releases, err := c.listGitHubReleases(ctx)
	if err != nil {
		return "", githubRelease{}, err
	}
	var candidates []githubServiceRelease
	for _, release := range releases {
		if candidate, ok := githubServiceReleaseForPlatform(release, platform); ok {
			candidates = append(candidates, candidate)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return compareServicePackageVersions(candidates[i].version, candidates[j].version) > 0
	})
	if len(candidates) == 0 {
		return "", githubRelease{}, fmt.Errorf("resolve latest service package version for %s: no matching GitHub release archive/manifest assets found", platform)
	}
	return candidates[0].version, candidates[0].release, nil
}

func githubServiceReleaseForPlatform(release githubRelease, platform string) (githubServiceRelease, bool) {
	if release.Draft {
		return githubServiceRelease{}, false
	}
	version, ok := serviceVersionFromReleaseTag(release.TagName)
	if !ok {
		return githubServiceRelease{}, false
	}
	if _, ok := parseServicePackageSemver(version); !ok {
		return githubServiceRelease{}, false
	}
	fileName, err := serviceArchiveFileName(platform, version)
	if err != nil {
		return githubServiceRelease{}, false
	}
	_, archive := findGitHubReleaseAsset(release, fileName)
	_, manifest := findGitHubReleaseAsset(release, fileName+servicePackageManifestSuffix)
	return githubServiceRelease{version: version, release: release}, archive && manifest
}

var errGitHubReleaseNotFound = errors.New("GitHub release not found")

func (c *githubReleaseClient) resolveVersionRelease(ctx context.Context, version string) (githubRelease, error) {
	baseURL, err := c.manager.releaseAPIURL()
	if err != nil {
		return githubRelease{}, err
	}
	var last error
	// Retain existing service releases; new CLI releases carry controllers too.
	for _, tag := range []string{serviceReleaseTag(version), "v" + strings.TrimPrefix(version, "v")} {
		release, err := c.releaseAtTag(ctx, baseURL, tag)
		if err == nil {
			return release, nil
		}
		if !errors.Is(err, errGitHubReleaseNotFound) {
			return githubRelease{}, err
		}
		last = err
	}
	return githubRelease{}, last
}

func (c *githubReleaseClient) releaseAtTag(ctx context.Context, baseURL, tag string) (githubRelease, error) {
	releaseURL, err := url.JoinPath(baseURL, "tags", tag)
	if err != nil {
		return githubRelease{}, fmt.Errorf("build GitHub service release URL: %w", err)
	}
	var release githubRelease
	if err := c.fetchGitHubJSON(ctx, releaseURL, "get GitHub service release", &release); err != nil {
		return githubRelease{}, err
	}
	if release.Draft {
		return githubRelease{}, fmt.Errorf("GitHub service release %s is a draft", tag)
	}
	if release.TagName != tag {
		return githubRelease{}, fmt.Errorf("GitHub service release tag %q does not match %s", release.TagName, tag)
	}
	return release, nil
}

func (c *githubReleaseClient) listGitHubReleases(ctx context.Context) ([]githubRelease, error) {
	baseURL, err := c.manager.releaseAPIURL()
	if err != nil {
		return nil, err
	}
	var releases []githubRelease
	for page := 1; ; page++ {
		listURL, err := withGitHubPaginationQuery(baseURL, page)
		if err != nil {
			return nil, fmt.Errorf("list GitHub service releases: %w", err)
		}
		var pageReleases []githubRelease
		if err := c.fetchGitHubJSON(ctx, listURL, "list GitHub service releases", &pageReleases); err != nil {
			return nil, err
		}
		releases = append(releases, pageReleases...)
		if len(pageReleases) < 100 {
			break
		}
	}
	return releases, nil
}

func (c *githubReleaseClient) fetchGitHubJSON(ctx context.Context, requestURL, operation string, target any) error {
	resp, err := c.doRequest(ctx, requestURL, "application/vnd.github+json")
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		statusErr := httpStatusError(operation, "", requestURL, resp.StatusCode, resp.Body)
		if resp.StatusCode == http.StatusNotFound {
			statusErr = fmt.Errorf("%w: %w", errGitHubReleaseNotFound, statusErr)
		}
		if isGitHubAuthenticationStatus(resp.StatusCode) && isGitHubAuthenticationURL(requestURL) && c.token == "" {
			return fmt.Errorf("%w; if the repository is private, authenticate with `gh auth login` or set GH_TOKEN", statusErr)
		}
		return statusErr
	}
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return fmt.Errorf("%s: decode response: %w", operation, err)
	}
	return nil
}

func (c *githubReleaseClient) doRequest(ctx context.Context, requestURL, accept string) (*http.Response, error) {
	resp, err := c.doRequestOnce(ctx, requestURL, accept)
	if err != nil {
		return nil, err
	}
	if c.token != "" || !isGitHubAuthenticationStatus(resp.StatusCode) || !isGitHubAuthenticationURL(requestURL) {
		return resp, nil
	}

	token := c.resolveToken(ctx)
	if token == "" {
		return resp, nil
	}
	_ = resp.Body.Close()
	return c.doRequestOnce(ctx, requestURL, accept)
}

func (c *githubReleaseClient) doRequestOnce(ctx context.Context, requestURL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.token != "" && isGitHubAuthenticationURL(requestURL) {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := *c.manager.httpClient()
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !isGitHubAuthenticationURL(next.URL.String()) {
			next.Header.Del("Authorization")
		}
		if previousRedirect != nil {
			return previousRedirect(next, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return client.Do(req)
}

func (c *githubReleaseClient) resolveToken(ctx context.Context) string {
	if c.tokenLookupAttempted {
		return c.token
	}
	c.tokenLookupAttempted = true

	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			c.token = token
			return c.token
		}
	}

	resolver := c.manager.ResolveGitHubToken
	if resolver == nil {
		resolver = githubCLIToken
	}
	token, err := resolver(ctx)
	if err == nil {
		c.token = strings.TrimSpace(token)
	}
	return c.token
}

func githubCLIToken(ctx context.Context) (string, error) {
	binary, err := systemcmd.GitHubCLIPath()
	if err != nil {
		return "", err
	}
	output, err := exec.CommandContext(ctx, binary, "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(output))
	if token == "" {
		return "", fmt.Errorf("GitHub CLI returned an empty authentication token")
	}
	return token, nil
}

func isGitHubAuthenticationStatus(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound
}

func isGitHubAuthenticationURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || (parsed.Port() != "" && parsed.Port() != "443") {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "api.github.com", "github.com":
		return true
	default:
		return false
	}
}

func (m ServicePackageManager) releaseAPIURL() (string, error) {
	value := strings.TrimSpace(m.ReleaseAPIURL)
	if value == "" {
		value = DefaultServiceReleaseAPIURL
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("service release API URL must be an absolute URL")
	}
	return strings.TrimRight(value, "/"), nil
}

func withGitHubPaginationQuery(baseURL string, page int) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("per_page", "100")
	query.Set("page", strconv.Itoa(page))
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func serviceReleaseTag(version string) string {
	return serviceReleaseTagPrefix + strings.TrimPrefix(strings.TrimSpace(version), "v")
}

func serviceVersionFromReleaseTag(tag string) (string, bool) {
	tag = strings.TrimSpace(tag)
	prefix := serviceReleaseTagPrefix
	if !strings.HasPrefix(tag, prefix) {
		prefix = "v"
	}
	if !strings.HasPrefix(tag, prefix) {
		return "", false
	}
	version := strings.TrimSpace(strings.TrimPrefix(tag, prefix))
	if version == "" || validateServicePackageVersion(version) != nil {
		return "", false
	}
	return version, true
}

func findGitHubReleaseAsset(release githubRelease, fileName string) (githubReleaseAsset, bool) {
	for _, asset := range release.Assets {
		if strings.TrimSpace(asset.Name) == fileName &&
			(strings.TrimSpace(asset.State) == "" || strings.EqualFold(strings.TrimSpace(asset.State), "uploaded")) &&
			(strings.TrimSpace(asset.URL) != "" || strings.TrimSpace(asset.BrowserDownloadURL) != "") {
			return asset, true
		}
	}
	return githubReleaseAsset{}, false
}

func compareServicePackageVersions(left, right string) int {
	leftParts, leftOK := parseServicePackageSemver(left)
	rightParts, rightOK := parseServicePackageSemver(right)
	if leftOK && rightOK {
		for i := range leftParts {
			switch {
			case leftParts[i] > rightParts[i]:
				return 1
			case leftParts[i] < rightParts[i]:
				return -1
			}
		}
		leftPrerelease := servicePackagePrerelease(left)
		rightPrerelease := servicePackagePrerelease(right)
		switch {
		case leftPrerelease == "" && rightPrerelease != "":
			return 1
		case leftPrerelease != "" && rightPrerelease == "":
			return -1
		default:
			return compareServicePackagePrereleases(leftPrerelease, rightPrerelease)
		}
	}
	return strings.Compare(left, right)
}

func parseServicePackageSemver(version string) ([3]int, bool) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	core, _, _ := strings.Cut(version, "-")
	return parseServicePackageVersionCore(core)
}

func parseServicePackageVersionCore(version string) ([3]int, bool) {
	var parts [3]int
	segments := strings.Split(strings.TrimSpace(version), ".")
	if len(segments) != len(parts) {
		return parts, false
	}
	for i, segment := range segments {
		if segment == "" {
			return parts, false
		}
		value, err := strconv.Atoi(segment)
		if err != nil {
			return parts, false
		}
		parts[i] = value
	}
	return parts, true
}

func servicePackagePrerelease(version string) string {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	_, prerelease, ok := strings.Cut(version, "-")
	if !ok {
		return ""
	}
	return prerelease
}

func compareServicePackagePrereleases(left, right string) int {
	leftParts := servicePackagePrereleaseIdentifiers(left)
	rightParts := servicePackagePrereleaseIdentifiers(right)
	for index := 0; index < len(leftParts) && index < len(rightParts); index++ {
		if result := compareServicePackagePrereleaseIdentifier(leftParts[index], rightParts[index]); result != 0 {
			return result
		}
	}
	return cmp.Compare(len(leftParts), len(rightParts))
}

func servicePackagePrereleaseIdentifiers(value string) []string {
	// Keep natural ordering for the project's dev-v<number> tags. Other
	// identifiers follow SemVer's dot-separated numeric and lexical rules.
	if number, ok := strings.CutPrefix(value, "dev-v"); ok {
		if _, numeric := servicePackagePrereleaseNumber(number); numeric {
			value = "dev." + number
		}
	}
	return strings.Split(value, ".")
}

func compareServicePackagePrereleaseIdentifier(left, right string) int {
	leftNumber, leftNumeric := servicePackagePrereleaseNumber(left)
	rightNumber, rightNumeric := servicePackagePrereleaseNumber(right)
	switch {
	case leftNumeric && rightNumeric:
		// Compare digit counts first to avoid integer overflow for long identifiers.
		if result := cmp.Compare(len(leftNumber), len(rightNumber)); result != 0 {
			return result
		}
		return strings.Compare(leftNumber, rightNumber)
	case leftNumeric:
		return -1
	case rightNumeric:
		return 1
	default:
		return strings.Compare(left, right)
	}
}

func servicePackagePrereleaseNumber(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return "", false
		}
	}
	return strings.TrimLeft(value, "0"), true
}

func (c *githubReleaseClient) downloadArchive(ctx context.Context, asset githubReleaseAsset, localPath string, progress ServicePackageProgressFunc) error {
	downloadURL := strings.TrimSpace(asset.URL)
	accept := "application/octet-stream"
	if downloadURL == "" {
		downloadURL = strings.TrimSpace(asset.BrowserDownloadURL)
		accept = ""
	}
	if downloadURL == "" {
		return fmt.Errorf("GitHub release asset download URL is required")
	}
	return c.downloadAsset(ctx, asset, downloadURL, accept, localPath, progress)
}

func (c *githubReleaseClient) downloadAsset(ctx context.Context, asset githubReleaseAsset, downloadURL, accept, localPath string, progress ServicePackageProgressFunc) error {
	resp, err := c.doRequest(ctx, downloadURL, accept)
	if err != nil {
		return fmt.Errorf(downloadServicePackageError, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return httpStatusError("download service package", asset.Name, downloadURL, resp.StatusCode, resp.Body)
	}
	return cacheGitHubAssetResponse(asset, resp, localPath, progress)
}

func cacheGitHubAssetResponse(asset githubReleaseAsset, resp *http.Response, localPath string, progress ServicePackageProgressFunc) error {
	file, err := os.CreateTemp(filepath.Dir(localPath), filepath.Base(localPath)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create cached service package: %w", err)
	}
	tmpPath := file.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := writeGitHubAssetResponse(file, asset, resp, progress); err != nil {
		_ = file.Close()
		return fmt.Errorf("write cached service package: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close cached service package: %w", err)
	}
	if err := verifyGitHubAssetDigest(tmpPath, asset.Digest); err != nil {
		return err
	}
	if err := validateDownloadedServicePackage(tmpPath); err != nil {
		return fmt.Errorf("validate downloaded service package: %w", err)
	}
	if err := finalizeCachedArchive(tmpPath, localPath); err != nil {
		return fmt.Errorf("finalize cached service package: %w", err)
	}
	return nil
}

func writeGitHubAssetResponse(file io.Writer, asset githubReleaseAsset, resp *http.Response, progress ServicePackageProgressFunc) error {
	reader := io.Reader(resp.Body)
	manifest := strings.HasSuffix(strings.TrimSpace(asset.Name), servicePackageManifestSuffix)
	if manifest {
		reader = io.LimitReader(reader, maxServicePackageManifestBytes+1)
	}
	written, err := copyWithProgress(file, reader, resp.ContentLength, "Downloaded NOCA services package", progress)
	if err == nil && manifest && written > maxServicePackageManifestBytes {
		return errors.New("signed service manifest exceeds size limit")
	}
	return err
}

func verifyGitHubAssetDigest(archivePath, digest string) error {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return nil
	}
	algorithm, expected, ok := strings.Cut(digest, ":")
	if !ok || !strings.EqualFold(strings.TrimSpace(algorithm), "sha256") {
		return fmt.Errorf("unsupported GitHub release asset digest %q", digest)
	}
	expected = strings.ToLower(strings.TrimSpace(expected))
	if len(expected) != sha256.Size*2 {
		return fmt.Errorf("invalid GitHub release asset SHA-256 digest %q", digest)
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return fmt.Errorf("invalid GitHub release asset SHA-256 digest %q", digest)
	}

	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("verify GitHub release asset digest: %w", err)
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("verify GitHub release asset digest: %w", err)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != expected {
		return fmt.Errorf("verify GitHub release asset digest: SHA-256 mismatch: got %s, want %s", actual, expected)
	}
	return nil
}
