// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ansy/oca/internal/config"
)

type servicePackageEnsureWorkflow struct {
	manager   ServicePackageManager
	platform  string
	version   string
	progress  ServicePackageProgressFunc
	fileName  string
	cacheDir  string
	localPath string
	github    *githubReleaseClient
	release   githubRelease
}

func newServicePackageEnsureWorkflow(manager ServicePackageManager, platform, version string, progress ServicePackageProgressFunc) *servicePackageEnsureWorkflow {
	return &servicePackageEnsureWorkflow{
		manager:  manager,
		platform: strings.TrimSpace(platform),
		version:  strings.TrimSpace(version),
		progress: progress,
		github:   &githubReleaseClient{manager: manager},
	}
}

func (w *servicePackageEnsureWorkflow) run(ctx context.Context) (ServicePackageRef, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := w.initialize(ctx); err != nil {
		return ServicePackageRef{}, err
	}
	if ref, found, err := w.initialCachedPackage(ctx); found || err != nil {
		return ref, err
	}
	return w.ensureUnderLock(ctx)
}

func (w *servicePackageEnsureWorkflow) initialize(ctx context.Context) error {
	if w.version == "" {
		w.version = strings.TrimSpace(w.manager.Version)
	}
	if isRequestedDevelopmentServiceVersion(w.version) {
		w.version = normalizeDevelopmentServiceVersion(w.version)
	}
	if strings.TrimSpace(w.manager.CacheDir) == "" {
		return fmt.Errorf("service package cache dir is required")
	}
	if _, err := serviceArchiveExtension(w.platform); err != nil {
		return err
	}
	if err := w.resolveVersion(ctx); err != nil {
		return err
	}
	w.version = strings.TrimPrefix(w.version, "v")
	fileName, err := serviceArchiveFileName(w.platform, w.version)
	if err != nil {
		return err
	}
	w.fileName = fileName
	cacheDir, err := config.EnsureDir(w.manager.CacheDir)
	if err != nil {
		return fmt.Errorf("ensure service package cache dir: %w", err)
	}
	w.cacheDir = cacheDir
	servicePackageProgress(w.progress, "Using service package cache: %s", cacheDir)
	w.localPath = filepath.Join(cacheDir, fileName)
	return nil
}

func (w *servicePackageEnsureWorkflow) resolveVersion(ctx context.Context) error {
	if !shouldResolveLatestServicePackageVersion(w.version) {
		return validateServicePackageVersion(w.version)
	}
	if w.manager.AWS {
		return fmt.Errorf("AWS S3 service package downloads require an explicit version; set noca_services_version or pass --service-tag")
	}
	servicePackageProgress(w.progress, "Listing NOCA service releases on GitHub")
	version, release, err := w.github.resolveLatestVersion(ctx, w.platform)
	if err != nil {
		return err
	}
	w.version = version
	w.release = release
	servicePackageProgress(w.progress, "Latest NOCA services version selected: %s", w.version)
	return nil
}

func (w *servicePackageEnsureWorkflow) initialCachedPackage(ctx context.Context) (ServicePackageRef, bool, error) {
	ref, err := servicePackageRefFromCache(ctx, w.platform, w.version, w.fileName, w.localPath)
	if err == nil {
		servicePackageProgress(w.progress, "Using cached NOCA services package: %s", ref.LocalPath)
		return ref, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) && !isInvalidServicePackageCacheError(err) {
		return ServicePackageRef{}, false, err
	}
	return ServicePackageRef{}, false, nil
}

func (w *servicePackageEnsureWorkflow) ensureUnderLock(ctx context.Context) (ServicePackageRef, error) {
	servicePackageProgress(w.progress, "Waiting for service package cache lock")
	lock := newArchiveLock(w.localPath + ".lock")
	lockCtx, cancel := context.WithTimeout(ctx, servicePackageLockAcquireTimeout)
	defer cancel()
	locked, err := lock.TryLockContext(lockCtx, lockPollInterval)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(lockCtx.Err(), context.DeadlineExceeded) {
			return ServicePackageRef{}, fmt.Errorf("acquire service package lock: timed out after %s", servicePackageLockAcquireTimeout)
		}
		return ServicePackageRef{}, fmt.Errorf("acquire service package lock: %w", err)
	}
	if !locked {
		return ServicePackageRef{}, fmt.Errorf("acquire service package lock: timed out after %s", servicePackageLockAcquireTimeout)
	}
	defer func() { _ = lock.Unlock() }()

	if ref, found, err := w.cachedPackageUnderLock(ctx); found || err != nil {
		return ref, err
	}
	if err := w.downloadPackage(ctx); err != nil {
		return ServicePackageRef{}, err
	}
	servicePackageProgress(w.progress, "NOCA services package cached: %s", w.localPath)
	return servicePackageRefFromCache(ctx, w.platform, w.version, w.fileName, w.localPath)
}

func (w *servicePackageEnsureWorkflow) cachedPackageUnderLock(ctx context.Context) (ServicePackageRef, bool, error) {
	ref, err := servicePackageRefFromCache(ctx, w.platform, w.version, w.fileName, w.localPath)
	if err == nil {
		servicePackageProgress(w.progress, "Using cached NOCA services package: %s", ref.LocalPath)
		return ref, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return ServicePackageRef{}, false, nil
	}
	if !isInvalidServicePackageCacheError(err) {
		return ServicePackageRef{}, false, err
	}
	servicePackageProgress(w.progress, "Removing invalid cached NOCA services package: %s", w.localPath)
	if removeErr := os.RemoveAll(w.localPath); removeErr != nil {
		return ServicePackageRef{}, false, fmt.Errorf("remove invalid service package cache entry: %w", removeErr)
	}
	if removeErr := os.Remove(w.localPath + servicePackageManifestSuffix); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return ServicePackageRef{}, false, fmt.Errorf("remove invalid service package manifest: %w", removeErr)
	}
	return ServicePackageRef{}, false, nil
}

func (w *servicePackageEnsureWorkflow) downloadPackage(ctx context.Context) error {
	dir, err := os.MkdirTemp(w.cacheDir, ".service-package-*")
	if err != nil {
		return fmt.Errorf("create service verification directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	archivePath := filepath.Join(dir, w.fileName)
	manifestPath := archivePath + servicePackageManifestSuffix
	if err := w.downloadPair(ctx, archivePath, manifestPath); err != nil {
		return err
	}
	servicePackageProgress(w.progress, "Verifying signed NOCA services package: %s", w.fileName)
	ref := ServicePackageRef{Platform: w.platform, Version: w.version, FileName: w.fileName}
	if err := verifySignedServicePackage(ctx, ref, archivePath, manifestPath); err != nil {
		return fmt.Errorf("verify service package: %w", err)
	}
	if err := validateServiceTransportManifest(archivePath); err != nil {
		return err
	}
	return w.publishVerifiedPair(archivePath, manifestPath)
}

func (w *servicePackageEnsureWorkflow) publishVerifiedPair(archivePath, manifestPath string) error {
	for _, path := range []string{archivePath, manifestPath} {
		if err := os.Chmod(path, 0o600); err != nil {
			return fmt.Errorf("protect verified service package: %w", err)
		}
	}
	if err := os.Rename(manifestPath, w.localPath+servicePackageManifestSuffix); err != nil {
		return fmt.Errorf("cache signed service manifest: %w", err)
	}
	if err := finalizeCachedArchive(archivePath, w.localPath); err != nil {
		_ = os.Remove(w.localPath + servicePackageManifestSuffix)
		return fmt.Errorf("cache verified service archive: %w", err)
	}
	return nil
}

func (w *servicePackageEnsureWorkflow) downloadPair(ctx context.Context, archivePath, manifestPath string) error {
	if isDevelopmentServiceVersion(w.version) {
		return w.downloadDevelopmentPair(ctx, archivePath, manifestPath)
	}
	if w.manager.AWS {
		servicePackageProgress(w.progress, "Downloading NOCA services package from S3: %s", w.fileName)
		if err := w.manager.downloadS3Archive(ctx, w.fileName, archivePath); err != nil {
			return err
		}
		return w.manager.downloadS3Archive(ctx, w.fileName+servicePackageManifestSuffix, manifestPath)
	}
	return w.downloadGitHubPair(ctx, archivePath, manifestPath)
}

func (w *servicePackageEnsureWorkflow) downloadGitHubPair(ctx context.Context, archivePath, manifestPath string) error {
	if w.release.TagName == "" {
		release, err := w.github.resolveVersionRelease(ctx, w.version)
		if err != nil {
			return err
		}
		w.release = release
	}
	archive, ok := findGitHubReleaseAsset(w.release, w.fileName)
	if !ok {
		return fmt.Errorf("GitHub service release %s does not contain asset %s", w.release.TagName, w.fileName)
	}
	manifest, ok := findGitHubReleaseAsset(w.release, w.fileName+servicePackageManifestSuffix)
	if !ok {
		return fmt.Errorf("GitHub service release %s does not contain required signed manifest %s", w.release.TagName, w.fileName+servicePackageManifestSuffix)
	}
	servicePackageProgress(w.progress, "Downloading NOCA services package from GitHub: %s", w.fileName)
	if err := w.github.downloadArchive(ctx, archive, archivePath, w.progress); err != nil {
		return err
	}
	return w.github.downloadArchive(ctx, manifest, manifestPath, nil)
}
