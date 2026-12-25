// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"ansy/oca/internal/systemcmd"
	"github.com/gofrs/flock"
)

type ServicePackageRef struct {
	Platform  string
	Version   string
	FileName  string
	LocalPath string
}

type serviceTransportManifest struct {
	Version  int               `json:"version"`
	Services map[string]string `json:"services"`
}

const (
	decodeServicePackageResponseError = "decode %s: %w"
	downloadServicePackageError       = "download service package: %w"
	serviceTransportManifestName      = "service-transport.json"
)

type ServicePackageProgressFunc func(string)

type ServicePackageManager struct {
	CacheDir           string
	Version            string
	AWS                bool
	S3BaseURI          string
	S3Downloader       S3Downloader
	ReleaseAPIURL      string
	HTTPClient         *http.Client
	ResolveGitHubToken func(context.Context) (string, error)
}

type S3Downloader interface {
	Download(context.Context, string, string) error
}

type AWSS3Downloader struct{}

func (AWSS3Downloader) Download(ctx context.Context, sourceURI, destination string) error {
	awsCLIPath, err := systemcmd.AWSCLIPath()
	if err != nil {
		return err
	}
	output, err := exec.CommandContext(ctx, awsCLIPath, "s3", "cp", "--only-show-errors", sourceURI, destination).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			return fmt.Errorf("aws s3 cp: %w", err)
		}
		return fmt.Errorf("aws s3 cp: %w: %s", err, detail)
	}
	return nil
}

var renameCachedArchive = os.Rename
var servicePackageLockAcquireTimeout = 2 * time.Second

const maxHTTPErrorBodyBytes = 4096
const DefaultServiceReleaseAPIURL = "https://api.github.com/repos/NVIDIA/NOCA/releases"
const serviceReleaseTagPrefix = "services-v"
const ServicePackageHTTPTimeout = 5 * time.Minute

var newArchiveLock = func(path string) archiveLock {
	return flock.New(path, flock.SetPermissions(0o600))
}

type archiveLock interface {
	TryLockContext(context.Context, time.Duration) (bool, error)
	Unlock() error
}

type invalidServicePackageCacheError struct {
	path   string
	reason string
}

func (e *invalidServicePackageCacheError) Error() string {
	return fmt.Sprintf("invalid service package cache entry %q: %s", e.path, e.reason)
}

func (m ServicePackageManager) Ensure(ctx context.Context, platform, version string) (ServicePackageRef, error) {
	return m.EnsureWithProgress(ctx, platform, version, nil)
}

func (m ServicePackageManager) EnsureWithProgress(ctx context.Context, platform, version string, progress ServicePackageProgressFunc) (ServicePackageRef, error) {
	return newServicePackageEnsureWorkflow(m, platform, version, progress).run(ctx)
}

func (m ServicePackageManager) downloadS3Archive(ctx context.Context, fileName, localPath string) error {
	baseURI := strings.TrimSpace(m.S3BaseURI)
	parsed, err := url.Parse(baseURI)
	if err != nil || parsed.Scheme != "s3" || strings.TrimSpace(parsed.Host) == "" {
		return fmt.Errorf("service package S3 base URI must be a valid s3:// URI; set NOCA_SERVICE_PACKAGE_S3_BASE_URI or service_package_s3_base_uri")
	}
	sourceURI := strings.TrimRight(baseURI, "/") + "/" + fileName

	file, err := os.CreateTemp(filepath.Dir(localPath), filepath.Base(localPath)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create cached service package: %w", err)
	}
	tmpPath := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close cached service package: %w", err)
	}
	if err := os.Remove(tmpPath); err != nil {
		return fmt.Errorf("prepare cached service package: %w", err)
	}

	downloader := m.S3Downloader
	if downloader == nil {
		downloader = AWSS3Downloader{}
	}
	if err := downloader.Download(ctx, sourceURI, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("download service package from %s: %w", sourceURI, err)
	}
	if err := validateDownloadedServicePackage(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("validate downloaded service package: %w", err)
	}
	if err := finalizeCachedArchive(tmpPath, localPath); err != nil {
		return fmt.Errorf("finalize cached service package: %w", err)
	}
	return nil
}

func servicePackageProgress(progress ServicePackageProgressFunc, format string, args ...any) {
	if progress == nil {
		return
	}
	progress(fmt.Sprintf(format, args...))
}

func shouldResolveLatestServicePackageVersion(version string) bool {
	version = strings.TrimSpace(version)
	return version == "" || strings.EqualFold(version, "latest")
}

func servicePackageRefFromCache(ctx context.Context, platform, version, fileName, localPath string) (ServicePackageRef, error) {
	ref := ServicePackageRef{Platform: platform, Version: version, FileName: fileName, LocalPath: localPath}
	if err := verifyCachedServicePackage(ctx, ref); err != nil {
		if ctx.Err() != nil {
			return ServicePackageRef{}, ctx.Err()
		}
		return ServicePackageRef{}, &invalidServicePackageCacheError{path: localPath, reason: err.Error()}
	}
	if err := validateDownloadedServicePackage(localPath); err != nil {
		return ServicePackageRef{}, &invalidServicePackageCacheError{path: localPath, reason: err.Error()}
	}
	if err := validateServiceTransportManifest(localPath); err != nil {
		return ServicePackageRef{}, &invalidServicePackageCacheError{path: localPath, reason: err.Error()}
	}
	return ref, nil
}

func validateServiceTransportManifest(archivePath string) error {
	var manifest []byte
	var err error
	switch {
	case strings.HasSuffix(archivePath, ".tar.gz"):
		manifest, err = readTarGzEntry(archivePath, serviceTransportManifestName)
	case strings.HasSuffix(archivePath, ".zip"):
		manifest, err = readZipEntry(archivePath, serviceTransportManifestName)
	default:
		return fmt.Errorf("unsupported service package archive format")
	}
	if err != nil {
		return err
	}
	if len(manifest) == 0 {
		return fmt.Errorf("missing required %s", serviceTransportManifestName)
	}

	var decoded serviceTransportManifest
	if err := json.Unmarshal(manifest, &decoded); err != nil {
		return fmt.Errorf(decodeServicePackageResponseError, serviceTransportManifestName, err)
	}
	if decoded.Version != 1 {
		return fmt.Errorf("unsupported %s version %d", serviceTransportManifestName, decoded.Version)
	}
	if len(decoded.Services) != 3 ||
		decoded.Services["computer_use"] != "https" ||
		decoded.Services["browser_use"] != "https" ||
		decoded.Services["terminal_use"] != "https" {
		return fmt.Errorf("unsupported service mapping in %s", serviceTransportManifestName)
	}
	return nil
}

func readTarGzEntry(archivePath, entryName string) ([]byte, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()

	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if path.Base(header.Name) != entryName || header.FileInfo().IsDir() {
			continue
		}
		return io.ReadAll(io.LimitReader(reader, 64*1024))
	}
}

func readZipEntry(archivePath, entryName string) ([]byte, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	for _, file := range reader.File {
		if path.Base(file.Name) != entryName || file.FileInfo().IsDir() {
			continue
		}
		entry, err := file.Open()
		if err != nil {
			return nil, err
		}
		contents, readErr := io.ReadAll(io.LimitReader(entry, 64*1024))
		closeErr := entry.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return contents, nil
	}
	return nil, nil
}

func serviceArchiveFileName(platform, version string) (string, error) {
	platform = strings.TrimSpace(platform)
	version = strings.TrimSpace(version)
	if platform == "" {
		return "", fmt.Errorf("service package platform is required")
	}
	if version == "" {
		return "", fmt.Errorf("service package version is required")
	}
	if err := validateServicePackageVersion(version); err != nil {
		return "", err
	}

	ext, err := serviceArchiveExtension(platform)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("noca-controllers-%s-v%s.%s", platform, version, ext), nil
}

func serviceArchiveExtension(platform string) (string, error) {
	switch strings.TrimSpace(platform) {
	case linuxX8664ServicePlatform, linuxARM64ServicePlatform, macOSARM64ServicePlatform, macOSX8664ServicePlatform:
		return "tar.gz", nil
	case "windows":
		return "zip", nil
	default:
		return "", fmt.Errorf(unsupportedServicePackagePlatformError, platform)
	}
}

func validateServicePackageVersion(version string) error {
	if strings.ContainsAny(version, `/\`) {
		return fmt.Errorf("invalid service package version %q: contains path separator", version)
	}
	if strings.Contains(version, "..") {
		return fmt.Errorf("invalid service package version %q: contains path traversal", version)
	}
	for _, r := range version {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return fmt.Errorf("invalid service package version %q: contains unsupported characters", version)
		}
	}
	return nil
}

func finalizeCachedArchive(tmpPath, localPath string) error {
	if err := renameCachedArchive(tmpPath, localPath); err != nil {
		if !errors.Is(err, os.ErrExist) {
			_ = os.Remove(tmpPath)
			return err
		}

		info, statErr := os.Lstat(localPath)
		if statErr != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if !info.Mode().IsRegular() {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("invalid service package cache entry %q: not a regular file", localPath)
		}
		if info.Size() == 0 {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("invalid service package cache entry %q: empty file", localPath)
		}
		_ = os.Remove(tmpPath)
		return nil
	}
	if err := validateServicePackageFile(localPath); err != nil {
		_ = os.Remove(localPath)
		return err
	}
	return nil
}

func validateDownloadedServicePackage(path string) error {
	if err := validateServicePackageFile(path); err != nil {
		return err
	}
	switch {
	case strings.HasSuffix(path, ".tar.gz"):
		return validateTarGzServicePackage(path)
	case strings.HasSuffix(path, ".zip"):
		return validateZipServicePackage(path)
	}
	return nil
}

func validateServicePackageFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("invalid service package cache entry %q: not a regular file", path)
	}
	if info.Size() == 0 {
		return fmt.Errorf("invalid service package cache entry %q: empty file", path)
	}
	return nil
}

func validateTarGzServicePackage(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("invalid tar.gz archive %q: %w", path, err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	if _, err := tr.Next(); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("invalid tar.gz archive %q: empty archive", path)
		}
		return fmt.Errorf("invalid tar.gz archive %q: %w", path, err)
	}
	return nil
}

func validateZipServicePackage(path string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("invalid zip archive %q: %w", path, err)
	}
	defer func() { _ = reader.Close() }()

	if len(reader.File) == 0 {
		return fmt.Errorf("invalid zip archive %q: empty archive", path)
	}
	return nil
}

func isInvalidServicePackageCacheError(err error) bool {
	var invalid *invalidServicePackageCacheError
	return errors.As(err, &invalid)
}

func (m ServicePackageManager) httpClient() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return &http.Client{Timeout: ServicePackageHTTPTimeout}
}

func httpStatusError(operation, subject, requestURL string, statusCode int, body io.Reader) error {
	if subject != "" {
		message := fmt.Sprintf("%s %q from %s: unexpected status %d", operation, subject, requestURL, statusCode)
		if snippet := readHTTPErrorBodySnippet(body); snippet != "" {
			message = fmt.Sprintf("%s: %s", message, snippet)
		}
		return fmt.Errorf("%s", message)
	}

	message := fmt.Sprintf("%s: unexpected status %d from %s", operation, statusCode, requestURL)
	if snippet := readHTTPErrorBodySnippet(body); snippet != "" {
		message = fmt.Sprintf("%s: %s", message, snippet)
	}
	return fmt.Errorf("%s", message)
}

func readHTTPErrorBodySnippet(body io.Reader) string {
	if body == nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(body, maxHTTPErrorBodyBytes+1))
	if err != nil {
		return ""
	}
	truncated := len(data) > maxHTTPErrorBodyBytes
	if truncated {
		data = data[:maxHTTPErrorBodyBytes]
	}
	snippet := strings.TrimSpace(string(data))
	if snippet == "" {
		return ""
	}
	if truncated {
		return snippet + "...<truncated>"
	}
	return snippet
}
