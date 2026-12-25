// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxpkg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ansy/oca/security"
)

const signedTestDigest = "sha256:2f742a09baa7b33c765b466cb492ca5ac7f4a0f7dfd85b67f6a8325382a5e544"

func signatureClaims(repo, digest string) []byte {
	return []byte(`[{"critical":{"identity":{"docker-reference":"` + repo + `"},"image":{"docker-manifest-digest":"` + digest + `"},"type":"cosign container image signature"}}]`)
}

func inspectDigestRunner(ref string) DockerCommandRunner {
	return func(_ context.Context, _ map[string]string, _ io.Reader, _ io.Writer, args ...string) ([]byte, []byte, error) {
		if !reflect.DeepEqual(args[:5], []string{"image", "inspect", "--format", "{{json .RepoDigests}}", DefaultSandboxBaseImage}) && args[4] != AWSSandboxBaseImage {
			return nil, nil, errors.New("unexpected inspect arguments")
		}
		data, _ := json.Marshal([]string{ref})
		return data, nil, nil
	}
}

func TestVerifyBaseImagePinsDigestAndUsesEmbeddedKey(t *testing.T) {
	t.Setenv("NOCA_AGENT_SIGNATURE_REPOSITORY", "")
	ref := DefaultAgentImageRepo + "@" + signedTestDigest
	var keyPath string
	var progress bytes.Buffer
	manager := &Manager{CommandRunner: inspectDigestRunner(ref), Stdout: &progress}
	manager.CosignRunner = func(_ context.Context, env map[string]string, args ...string) ([]byte, []byte, error) {
		keyPath = args[2]
		assertVerificationKey(t, keyPath)
		want := []string{"verify", "--key", keyPath, "--new-bundle-format=false", "--insecure-ignore-tlog", ref}
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("Cosign args = %v, want %v", args, want)
		}
		if env["DOCKER_CONFIG"] != "/private/docker-auth" || env["COSIGN_REPOSITORY"] != DefaultAgentImageRepo+"/signatures" {
			t.Fatalf("verification env = %v", env)
		}
		return signatureClaims(DefaultAgentImageRepo, signedTestDigest), nil, nil
	}
	inputEnv := map[string]string{"DOCKER_CONFIG": "/private/docker-auth"}
	got, err := manager.VerifyBaseImage(t.Context(), DefaultSandboxBaseImage, inputEnv)
	if err != nil || got != ref {
		t.Fatalf("VerifyBaseImage() = %q, %v", got, err)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("temporary key was not removed: %v", err)
	}
	if _, ok := inputEnv["COSIGN_REPOSITORY"]; ok {
		t.Fatal("verification changed caller environment")
	}
}

func assertVerificationKey(t *testing.T, key string) {
	t.Helper()
	contents, err := os.ReadFile(key)
	if err != nil || string(contents) != security.AgentPublicKey() {
		t.Fatalf("verification key is not embedded public key: %v", err)
	}
	info, err := os.Stat(key)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("verification key mode: %v", err)
	}
}

func TestVerifyBaseImageFailsClosedAndHidesChildOutput(t *testing.T) {
	ref := DefaultAgentImageRepo + "@" + signedTestDigest
	for _, test := range []struct {
		name string
		data []byte
		err  error
	}{
		{"bad signature", nil, errors.New("exit status 1")},
		{"empty claims", []byte(`[]`), nil},
		{"bad JSON", []byte(`private-token-marker`), nil},
		{"wrong digest", signatureClaims(DefaultAgentImageRepo, "sha256:"+strings.Repeat("a", 64)), nil},
		{"wrong identity", signatureClaims("untrusted/agent", signedTestDigest), nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var progress bytes.Buffer
			manager := &Manager{CommandRunner: inspectDigestRunner(ref), Stdout: &progress}
			manager.CosignRunner = func(context.Context, map[string]string, ...string) ([]byte, []byte, error) {
				return test.data, []byte("private-token-marker"), test.err
			}
			got, err := manager.VerifyBaseImage(t.Context(), DefaultSandboxBaseImage, nil)
			if err == nil || got != "" {
				t.Fatalf("VerifyBaseImage() = %q, %v; want failure", got, err)
			}
			if strings.Contains(err.Error()+progress.String(), "private-token-marker") {
				t.Fatal("verification exposed child output")
			}
		})
	}
}

func TestVerifyBaseImageReportsSafeFailureHints(t *testing.T) {
	ref := DefaultAgentImageRepo + "@" + signedTestDigest
	for _, test := range []struct {
		name   string
		stderr string
		want   string
	}{
		{"unauthorized", "UNAUTHORIZED: authentication required", "registry access was denied"},
		{"denied", "DENIED: requested access to the resource is denied", "registry access was denied"},
		{"forbidden", "403 Forbidden", "registry access was denied"},
		{"missing signature", "no signatures found", "image or signature artifact was not found"},
		{"missing manifest", "MANIFEST_UNKNOWN: manifest unknown", "image or signature artifact was not found"},
		{"not found", "404 Not Found", "image or signature artifact was not found"},
		{"wrong signature", "no matching signatures: invalid signature", "no matching valid signature was verified"},
		{"crypto error", "crypto/ecdsa: verification error", "no matching valid signature was verified"},
		{"untrusted certificate", "x509: certificate signed by unknown authority", "registry TLS certificate could not be verified"},
		{"DNS failure", "lookup registry.example: no such host", "registry could not be reached"},
		{"connection refused", "dial tcp: connection refused", "registry could not be reached"},
		{"network timeout", "i/o timeout", "registry could not be reached"},
		{"TLS timeout", "TLS handshake timeout", "registry could not be reached"},
		{"unknown failure", "unexpected subprocess diagnostic", "verification could not complete"},
		{"empty stderr", "", "verification could not complete"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var progress bytes.Buffer
			failure := errors.New("exit status 1")
			manager := &Manager{CommandRunner: inspectDigestRunner(ref), Stdout: &progress}
			manager.CosignRunner = func(context.Context, map[string]string, ...string) ([]byte, []byte, error) {
				return []byte("private-stdout-marker"), []byte(test.stderr + "\nAuthorization: Bearer private-stderr-marker"), failure
			}
			got, err := manager.VerifyBaseImage(t.Context(), DefaultSandboxBaseImage, nil)
			if got != "" || !errors.Is(err, failure) {
				t.Fatalf("VerifyBaseImage() = %q, %v; want failure", got, err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %q; want hint %q", err, test.want)
			}
			if strings.Contains(err.Error()+progress.String(), "private-") {
				t.Fatal("verification exposed child output")
			}
		})
	}
}

func TestVerifyBaseImageCancellationKeepsContextError(t *testing.T) {
	for _, test := range []struct {
		name       string
		newContext func(context.Context) (context.Context, context.CancelFunc)
		err        error
	}{
		{"cancelled", context.WithCancel, context.Canceled},
		{"timeout", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithDeadline(ctx, time.Now().Add(-time.Second))
		}, context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := test.newContext(t.Context())
			defer cancel()
			manager := &Manager{CommandRunner: inspectDigestRunner(DefaultAgentImageRepo + "@" + signedTestDigest)}
			manager.CosignRunner = func(context.Context, map[string]string, ...string) ([]byte, []byte, error) {
				cancel()
				return nil, []byte("private-token-marker"), errors.New("exit status 1")
			}
			got, err := manager.VerifyBaseImage(ctx, DefaultSandboxBaseImage, nil)
			if got != "" || !errors.Is(err, test.err) {
				t.Fatalf("VerifyBaseImage() = %q, %v; want %v", got, err, test.err)
			}
		})
	}
}

func TestSelectImageDigestRejectsMissingAndWrongRepository(t *testing.T) {
	for _, refs := range [][]string{nil, {}, {"evil/agent@" + signedTestDigest}, {DefaultAgentImageRepo + "@sha256:bad"}} {
		if _, err := selectImageDigest(DefaultSandboxBaseImage, refs); err == nil {
			t.Fatalf("accepted invalid repository digests %v", refs)
		}
	}
	ref := DefaultAgentImageRepo + "@" + signedTestDigest
	if _, err := selectImageDigest(DefaultAgentImageRepo+"@sha256:"+strings.Repeat("b", 64), []string{ref}); err == nil {
		t.Fatal("accepted another digest for pinned image")
	}
}

func TestAWSVerificationUsesECRAndMirroredClaims(t *testing.T) {
	t.Setenv("NOCA_AGENT_SIGNATURE_REPOSITORY", "")
	repo := "111122223333.dkr.ecr.us-east-2.amazonaws.com/noca/agent"
	ref := repo + "@" + signedTestDigest
	manager := &Manager{CommandRunner: inspectDigestRunner(ref)}
	manager.CosignRunner = func(_ context.Context, env map[string]string, args ...string) ([]byte, []byte, error) {
		if env["COSIGN_REPOSITORY"] != repo+"/signatures" || args[len(args)-1] != ref {
			t.Fatalf("AWS verification contacted wrong repository: %v, %v", env, args)
		}
		return signatureClaims(DefaultAgentImageRepo, signedTestDigest), nil, nil
	}
	if got, err := manager.VerifyBaseImage(t.Context(), AWSSandboxBaseImage, nil); err != nil || got != ref {
		t.Fatalf("VerifyBaseImage() = %q, %v", got, err)
	}
	if _, err := selectImageDigest(AWSSandboxBaseImage, []string{DefaultAgentImageRepo + "@" + signedTestDigest}); err == nil {
		t.Fatal("AWS mode selected a non-ECR digest")
	}
}

func TestSignatureRepositoryOverride(t *testing.T) {
	t.Setenv("NOCA_AGENT_SIGNATURE_REPOSITORY", "private.example/approved-signatures")
	env := signatureEnvironment(DefaultAgentImageRepo+"@"+signedTestDigest, nil)
	if env["COSIGN_REPOSITORY"] != "private.example/approved-signatures" {
		t.Fatalf("signature repository = %q", env["COSIGN_REPOSITORY"])
	}
}

func TestCosignBinaryRequiresAbsoluteExecutable(t *testing.T) {
	if _, err := cosignBinary("cosign"); err == nil || !strings.Contains(err.Error(), "NOCA_COSIGN_BIN") {
		t.Errorf("relative path should report NOCA_COSIGN_BIN, got %v", err)
	}
	file := filepath.Join(t.TempDir(), "cosign")
	if err := os.WriteFile(file, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOCA_COSIGN_BIN", file)
	manager := NewManager()
	if manager.CosignBinary != file {
		t.Fatalf("CosignBinary = %q, want %q from NOCA_COSIGN_BIN", manager.CosignBinary, file)
	}
	if got, err := cosignBinary(manager.CosignBinary); err != nil || got != file {
		t.Fatalf("cosignBinary() = %q, %v", got, err)
	}
	if _, err := cosignBinary(filepath.Dir(file)); err == nil || !strings.Contains(err.Error(), "NOCA_COSIGN_BIN") {
		t.Errorf("directory should report NOCA_COSIGN_BIN, got %v", err)
	}
}
