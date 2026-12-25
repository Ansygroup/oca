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
	"fmt"
	"io"
	"os"
	"strings"

	"ansy/oca/security"
)

const servicePackageManifestSuffix = ".manifest.json"
const maxServicePackageManifestBytes = 64 * 1024

var servicePackageSigningKey = func() string { return security.ServicePackagePublicKey }

type signedServicePackageEnvelope struct {
	Protected string `json:"protected"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

type servicePackageSignatureHeader struct {
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid"`
	Type      string `json:"typ"`
}

type signedServicePackagePayload struct {
	SchemaVersion int `json:"schema_version"`
	Artifact      struct {
		Name         string `json:"name"`
		SHA256       string `json:"sha256"`
		Size         int64  `json:"size"`
		Version      string `json:"version"`
		Platform     string `json:"platform"`
		Architecture string `json:"architecture"`
		MediaType    string `json:"media_type"`
	} `json:"artifact"`
	Build struct {
		System       string `json:"system"`
		ProjectID    string `json:"project_id"`
		ProjectPath  string `json:"project_path"`
		SourceCommit string `json:"source_commit"`
		SourceRef    string `json:"source_ref"`
		PipelineID   string `json:"pipeline_id"`
		PipelineURL  string `json:"pipeline_url"`
		JobID        string `json:"job_id"`
		JobURL       string `json:"job_url"`
	} `json:"build"`
}

func verifyCachedServicePackage(ctx context.Context, ref ServicePackageRef) error {
	return verifySignedServicePackage(ctx, ref, ref.LocalPath, ref.LocalPath+servicePackageManifestSuffix)
}

func verifySignedServicePackage(ctx context.Context, ref ServicePackageRef, archivePath, manifestPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := readServicePackageManifest(manifestPath)
	if err != nil {
		return fmt.Errorf("read signed service manifest: %w", err)
	}
	payload, err := verifyServicePackageEnvelope(data)
	if err != nil {
		return err
	}
	if err := validateSignedServiceIdentity(ref, payload); err != nil {
		return err
	}
	return verifyServiceArchiveDigest(ctx, archivePath, payload)
}

func readServicePackageManifest(path string) ([]byte, error) {
	if err := validateServicePackageFile(path); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxServicePackageManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxServicePackageManifestBytes {
		return nil, errors.New("signed service manifest exceeds size limit")
	}
	return data, nil
}

func decodeServiceManifestJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid signed service manifest JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("signed service manifest contains trailing JSON")
	}
	return nil
}

func decodeServiceManifestBase64(value string) ([]byte, error) {
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || value == "" || base64.RawURLEncoding.EncodeToString(data) != value {
		return nil, errors.New("invalid base64url in signed service manifest")
	}
	return data, nil
}

func trustedServicePackageKey() (ed25519.PublicKey, string, error) {
	block, rest := pem.Decode([]byte(servicePackageSigningKey()))
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, "", errors.New("invalid trusted service signing public key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, "", fmt.Errorf("parse trusted service signing public key: %w", err)
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, "", errors.New("trusted service signing key must use Ed25519")
	}
	digest := sha256.Sum256(block.Bytes)
	return key, "sha256:" + hex.EncodeToString(digest[:]), nil
}

func verifyServicePackageEnvelope(data []byte) (signedServicePackagePayload, error) {
	var envelope signedServicePackageEnvelope
	var payload signedServicePackagePayload
	if err := decodeServiceManifestJSON(data, &envelope); err != nil {
		return payload, err
	}
	if err := verifyServicePackageSignature(envelope); err != nil {
		return payload, err
	}
	decoded, err := decodeServiceManifestBase64(envelope.Payload)
	if err != nil {
		return payload, err
	}
	if err := decodeServiceManifestJSON(decoded, &payload); err != nil {
		return payload, err
	}
	return payload, nil
}

func verifyServicePackageSignature(envelope signedServicePackageEnvelope) error {
	key, keyID, err := trustedServicePackageKey()
	if err != nil {
		return err
	}
	decoded, err := decodeServiceManifestBase64(envelope.Protected)
	if err != nil {
		return err
	}
	var header servicePackageSignatureHeader
	if err := decodeServiceManifestJSON(decoded, &header); err != nil {
		return err
	}
	if header.Algorithm != "EdDSA" || header.KeyID != keyID || header.Type != "noca-service-package-manifest+jws" {
		return errors.New("signed service manifest header does not match the trusted key")
	}
	signature, err := decodeServiceManifestBase64(envelope.Signature)
	if err != nil {
		return err
	}
	if !ed25519.Verify(key, []byte(envelope.Protected+"."+envelope.Payload), signature) {
		return errors.New("service package signature verification failed")
	}
	return nil
}

func validateSignedServiceIdentity(ref ServicePackageRef, payload signedServicePackagePayload) error {
	version := strings.TrimPrefix(strings.TrimSpace(ref.Version), "v")
	name, err := serviceArchiveFileName(ref.Platform, version)
	if err != nil {
		return err
	}
	platform, arch, mediaType, err := serviceSigningTarget(ref.Platform)
	if err != nil {
		return err
	}
	artifact := payload.Artifact
	if payload.SchemaVersion != 1 || ref.FileName != name || artifact.Name != name ||
		artifact.Version != version || artifact.Platform != platform ||
		artifact.Architecture != arch || artifact.MediaType != mediaType {
		return errors.New("signed service manifest does not match the requested package identity")
	}
	return validateSignedServiceBuild(payload)
}

func serviceSigningTarget(platform string) (string, string, string, error) {
	if platform == "windows" {
		return "windows", "amd64", "application/zip", nil
	}
	osName, arch, ok := strings.Cut(platform, "-")
	if ok && (osName == "linux" || osName == "macos") && (arch == "x86_64" || arch == "arm64") {
		return osName, arch, "application/gzip", nil
	}
	return "", "", "", fmt.Errorf(unsupportedServicePackagePlatformError, platform)
}

func validateSignedServiceBuild(payload signedServicePackagePayload) error {
	b := payload.Build
	// The signature authenticates build provenance; the CI provider does not
	// select a download source or a trust key.
	for _, value := range []string{b.System, b.ProjectID, b.ProjectPath, b.SourceCommit, b.SourceRef, b.PipelineID, b.PipelineURL, b.JobID, b.JobURL} {
		if strings.TrimSpace(value) == "" {
			return errors.New("signed service manifest is missing build identity")
		}
	}
	versionRef := "v" + payload.Artifact.Version
	validRef := b.SourceRef == versionRef || b.SourceRef == "services-"+versionRef
	if isDevelopmentServiceVersion(payload.Artifact.Version) {
		validRef = b.SourceRef == "controllers-"+payload.Artifact.Version
	}
	if !validRef {
		return errors.New("signed service manifest has inconsistent build identity")
	}
	return nil
}

func verifyServiceArchiveDigest(ctx context.Context, path string, payload signedServicePackagePayload) error {
	if err := validateServicePackageFile(path); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	size, err := io.Copy(digest, serviceArchiveReader(func(data []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return file.Read(data)
	}))
	if err != nil {
		return fmt.Errorf("hash service archive: %w", err)
	}
	if size != payload.Artifact.Size || hex.EncodeToString(digest.Sum(nil)) != payload.Artifact.SHA256 {
		return errors.New("service archive size or SHA-256 does not match the signed manifest")
	}
	return nil
}

type serviceArchiveReader func([]byte) (int, error)

func (r serviceArchiveReader) Read(data []byte) (int, error) {
	return r(data)
}
