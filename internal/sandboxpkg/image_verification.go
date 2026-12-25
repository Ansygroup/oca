// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxpkg

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ansy/oca/internal/systemcmd"
	"ansy/oca/security"
)

type CosignCommandRunner func(context.Context, map[string]string, ...string) ([]byte, []byte, error)

// VerifyBaseImage verifies the pulled image by its manifest digest, not its
// mutable tag. The returned reference must be used for the sandbox build.
func (m *Manager) VerifyBaseImage(ctx context.Context, image string, env map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	ref, err := m.localImageDigest(ctx, image, env)
	if err != nil {
		return "", err
	}
	m.progressf("  [progress] verifying agent image signature for %s\n", ref)
	dir, err := os.MkdirTemp("", "noca-cosign-key-*")
	if err != nil {
		return "", fmt.Errorf("prepare agent verification key: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	key := filepath.Join(dir, "cosign.pub")
	if err := os.WriteFile(key, []byte(security.AgentPublicKey()), 0o600); err != nil {
		return "", fmt.Errorf("write agent verification key: %w", err)
	}
	verificationEnv := signatureEnvironment(ref, env)
	output, stderr, err := m.runCosign(ctx, verificationEnv, "verify", "--key", key, "--new-bundle-format=false", "--insecure-ignore-tlog", ref)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("verify agent image signature: %w", ctx.Err())
		}
		return "", fmt.Errorf("agent image signature verification failed for %s: %s: %w", ref, cosignFailureHint(stderr), err)
	}
	if err := validateVerifiedClaims(output, ref); err != nil {
		return "", err
	}
	m.progressf("  [progress] agent image signature verified; transparency-log verification is disabled for private signatures\n")
	return ref, nil
}

// cosignFailureHint maps known stderr messages to fixed troubleshooting hints.
// These are best-effort diagnostics, not verification decisions. Never echo
// subprocess output: registry responses can contain credentials or other secrets.
func cosignFailureHint(stderr []byte) string {
	message := strings.ToLower(string(stderr))
	switch {
	case strings.Contains(message, "unauthorized"), strings.Contains(message, "authentication required"), strings.Contains(message, "denied"), strings.Contains(message, "403 forbidden"):
		return "registry access was denied; check Docker credentials and read permissions for the image and signature repositories"
	case strings.Contains(message, "no signatures found"), strings.Contains(message, "manifest_unknown"), strings.Contains(message, "manifest unknown"), strings.Contains(message, "404 not found"):
		return "the image or signature artifact was not found; check the selected digest and NOCA_AGENT_SIGNATURE_REPOSITORY"
	case strings.Contains(message, "no matching signatures"), strings.Contains(message, "invalid signature"), strings.Contains(message, "verification error"):
		return "no matching valid signature was verified; use the approved image signed with the trusted key for this digest"
	case strings.Contains(message, "x509:"), strings.Contains(message, "tls: failed to verify certificate"):
		return "the registry TLS certificate could not be verified; check the registry certificate and local CA trust"
	case strings.Contains(message, "no such host"), strings.Contains(message, "connection refused"), strings.Contains(message, "i/o timeout"), strings.Contains(message, "tls handshake timeout"), strings.Contains(message, "context deadline exceeded"):
		return "the registry could not be reached; check DNS, network access, and registry availability"
	default:
		return "verification could not complete; check registry access, the signature repository, and whether this digest has an approved signature"
	}
}

func (m *Manager) localImageDigest(ctx context.Context, image string, env map[string]string) (string, error) {
	output, _, err := m.runDocker(ctx, env, nil, nil, "image", "inspect", "--format", "{{json .RepoDigests}}", image)
	if err != nil {
		return "", fmt.Errorf("inspect agent image for signature verification: %w", err)
	}
	var refs []string
	if err := json.Unmarshal(output, &refs); err != nil {
		return "", errors.New("agent image inspection did not return valid repository digests")
	}
	return selectImageDigest(image, refs)
}

func selectImageDigest(image string, refs []string) (string, error) {
	requestedRepo := imageRepository(image)
	for _, ref := range refs {
		repo, digest, ok := strings.Cut(ref, "@")
		if !ok || !validManifestDigest(digest) {
			continue
		}
		if image == AWSSandboxBaseImage {
			if isECRRepository(repo) {
				return ref, nil
			}
			continue
		}
		if repo == requestedRepo && (!strings.Contains(image, "@") || image == ref) {
			return ref, nil
		}
	}
	if image == AWSSandboxBaseImage {
		return "", fmt.Errorf("local AWS agent image needs an ECR repository digest and mirrored signatures; pull the signed ECR image before tagging %s", AWSSandboxBaseImage)
	}
	return "", fmt.Errorf("agent image %s has no matching immutable repository digest; pull the signed image before starting a sandbox", image)
}

func imageRepository(image string) string {
	if repo, _, ok := strings.Cut(image, "@"); ok {
		return repo
	}
	if colon := strings.LastIndex(image, ":"); colon > strings.LastIndex(image, "/") {
		return image[:colon]
	}
	return image
}

func validManifestDigest(digest string) bool {
	value, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func isECRRepository(repo string) bool {
	host, _, ok := strings.Cut(repo, "/")
	return ok && strings.Contains(host, ".dkr.ecr.") && (strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn"))
}

func signatureEnvironment(ref string, env map[string]string) map[string]string {
	result := make(map[string]string, len(env)+1)
	for key, value := range env {
		result[key] = value
	}
	repository := strings.TrimSpace(os.Getenv("NOCA_AGENT_SIGNATURE_REPOSITORY"))
	if repository == "" {
		repository = imageRepository(ref) + "/signatures"
	}
	result["COSIGN_REPOSITORY"] = repository
	return result
}

type verifiedImageClaims struct {
	Critical struct {
		Identity struct {
			DockerReference string `json:"docker-reference"`
		} `json:"identity"`
		Image struct {
			Digest string `json:"docker-manifest-digest"`
		} `json:"image"`
		Type string `json:"type"`
	} `json:"critical"`
}

func validateVerifiedClaims(output []byte, ref string) error {
	var claims []verifiedImageClaims
	if err := json.Unmarshal(output, &claims); err != nil || len(claims) == 0 {
		return errors.New("cosign did not return verified agent image claims")
	}
	repo, digest, _ := strings.Cut(ref, "@")
	for _, claim := range claims {
		identity := claim.Critical.Identity.DockerReference
		if claim.Critical.Image.Digest == digest && claim.Critical.Type == "cosign container image signature" && (identity == DefaultAgentImageRepo || identity == repo) {
			return nil
		}
	}
	return errors.New("verified agent image claims do not match the selected image digest or repository")
}

func (m *Manager) runCosign(ctx context.Context, env map[string]string, args ...string) ([]byte, []byte, error) {
	if m.CosignRunner != nil {
		return m.CosignRunner(ctx, env, args...)
	}
	binary, err := cosignBinary(m.CosignBinary)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func cosignBinary(configured string) (string, error) {
	if configured == "" {
		return systemcmd.CosignPath()
	}
	if !filepath.IsAbs(configured) {
		return "", errors.New(cosignBinaryEnv + " must be an absolute executable path")
	}
	info, err := os.Stat(configured)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return "", errors.New(cosignBinaryEnv + " must identify a regular executable")
	}
	return configured, nil
}
