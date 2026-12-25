// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
)

type verifiedPackages struct {
	fakePackages
	digest string
	err    error
	image  string
	env    map[string]string
	calls  int
}

func (p *verifiedPackages) VerifyBaseImage(_ context.Context, image string, env map[string]string) (string, error) {
	p.calls++
	p.image, p.env = image, cloneStringMap(env)
	return p.digest, p.err
}

func verificationManager(t *testing.T, p *verifiedPackages) (*Manager, *fakeReadyRuntime, string) {
	t.Helper()
	runtime := &fakeReadyRuntime{fakeRuntime: fakeRuntime{compat: openshell.Compatibility{SandboxPackage: "noca-ubuntu-24.04"}}}
	p.pkg = sandboxpkg.ExtractedPackage{Name: "noca-ubuntu-24.04", Path: "/unverified/package", Hash: "unverified"}
	auth := filepath.Join(t.TempDir(), "docker-auth")
	if err := os.Mkdir(auth, 0o700); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(NewStore(filepath.Join(t.TempDir(), "sandboxes.yaml")), runtime, p, io.Discard)
	manager.IDGenerator = func() string { return "verified-sandbox" }
	manager.RegistryPreparer = fakeRegistryPreparer{session: sandboxpkg.RegistrySession{DockerConfigDir: auth}}
	return manager, runtime, auth
}

func TestManagedCreateVerifiesAndRecordsPinnedAgentImage(t *testing.T) {
	var configs []sandboxpkg.PackageConfig
	ref := sandboxpkg.DefaultAgentImageRepo + "@sha256:" + strings.Repeat("a", 64)
	p := &verifiedPackages{digest: ref, fakePackages: fakePackages{configs: &configs}}
	manager, runtime, auth := verificationManager(t, p)
	view, err := manager.CreateManaged(t.Context(), CreateOptions{PullPolicy: sandboxpkg.PullPolicyNever})
	if err != nil {
		t.Fatal(err)
	}
	if p.calls != 1 || p.image != sandboxpkg.DefaultSandboxBaseImage || p.env["DOCKER_CONFIG"] != auth {
		t.Fatalf("verification = %d, %q, %v", p.calls, p.image, p.env)
	}
	if len(configs) != 2 || configs[1].BaseImage != ref || configs[1].AgentRuntime != sandboxpkg.RuntimeNative || runtime.createID == "" {
		t.Fatalf("pinned extraction/create = %v, %q", configs, runtime.createID)
	}
	if view.Record.SandboxBaseImage != ref || view.Record.AgentRuntime != sandboxpkg.RuntimeNative || view.Record.ImageVerificationSkipped {
		t.Fatalf("record = %+v", view.Record)
	}
}

func TestManagedCreateCanExplicitlySkipVerificationForLocalImages(t *testing.T) {
	for name, lite := range map[string]bool{"native": false, "lite": true} {
		t.Run(name, func(t *testing.T) { testUnsignedLocalImageCreation(t, lite) })
	}
}

func testUnsignedLocalImageCreation(t *testing.T, lite bool) {
	t.Helper()
	var configs []sandboxpkg.PackageConfig
	p := &verifiedPackages{err: errors.New("local image has no registry digest or signature"), fakePackages: fakePackages{configs: &configs}}
	manager, runtime, _ := verificationManager(t, p)
	var progress strings.Builder
	manager.Stdout = &progress
	image := "noca-agent:relay-fix"
	view, err := manager.CreateManaged(t.Context(), CreateOptions{
		AgentImage: image, PullPolicy: sandboxpkg.PullPolicyNever,
		SkipImageVerification: true, Lite: lite,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.calls != 0 || runtime.createID == "" || len(configs) != 1 || configs[0].BaseImage != image {
		t.Fatalf("local creation verified or replaced the image: calls=%d, create=%q, configs=%+v", p.calls, runtime.createID, configs)
	}
	if !view.Record.ImageVerificationSkipped || view.Record.SandboxBaseImage != image || view.Record.Lite != lite {
		t.Fatalf("skip metadata: %+v", view.Record)
	}
	stored, err := manager.Store.GetSandbox(view.Record.ID)
	if err != nil || !stored.ImageVerificationSkipped {
		t.Fatalf("skip metadata not persisted: %+v, %v", stored, err)
	}
	if !strings.Contains(progress.String(), "skipping agent image signature verification") {
		t.Fatal("creation did not report skipped verification")
	}
}

func TestManagedCreateSignatureFailureDoesNotCreateAndCleansAuth(t *testing.T) {
	badSignature := errors.New("invalid signature")
	p := &verifiedPackages{err: badSignature}
	manager, runtime, auth := verificationManager(t, p)
	_, err := manager.CreateManaged(t.Context(), CreateOptions{})
	if !errors.Is(err, badSignature) || runtime.createID != "" {
		t.Fatalf("CreateManaged() = %v, created %q", err, runtime.createID)
	}
	if _, err := os.Stat(auth); !os.IsNotExist(err) {
		t.Fatalf("auth was not removed: %v", err)
	}
	if _, err := manager.Store.GetSandbox("verified-sandbox"); err == nil {
		t.Fatal("saved an unverified sandbox")
	}
}

func TestAWSCreateVerifiesWithoutRegistryCredentials(t *testing.T) {
	p := &verifiedPackages{digest: "111122223333.dkr.ecr.us-east-2.amazonaws.com/noca/agent@sha256:" + strings.Repeat("a", 64)}
	manager, _, _ := verificationManager(t, p)
	var calls int
	manager.RegistryPreparer = fakeRegistryPreparer{prepareCalls: &calls}
	view, err := manager.CreateManaged(t.Context(), CreateOptions{AWS: true})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 || p.calls != 1 || p.image != sandboxpkg.AWSSandboxBaseImage || len(p.env) != 0 {
		t.Fatalf("AWS auth/verification = %d, %d, %q, %v", calls, p.calls, p.image, p.env)
	}
	if view.Record.AgentRuntime != sandboxpkg.RuntimeNative {
		t.Fatalf("runtime = %q", view.Record.AgentRuntime)
	}
}

func TestManagedCreateVerifiesCustomNativeAgentImage(t *testing.T) {
	image := "registry.example/team/noca-agent:v1"
	ref := "registry.example/team/noca-agent@sha256:" + strings.Repeat("a", 64)
	var configs []sandboxpkg.PackageConfig
	p := &verifiedPackages{digest: ref, fakePackages: fakePackages{configs: &configs}}
	manager, runtime, _ := verificationManager(t, p)
	view, err := manager.CreateManaged(t.Context(), CreateOptions{AgentImage: image})
	if err != nil {
		t.Fatal(err)
	}
	if p.calls != 1 || p.image != image || runtime.createID == "" {
		t.Fatalf("custom image verification/create = %d, %q, %q", p.calls, p.image, runtime.createID)
	}
	if len(configs) != 2 || configs[1].BaseImage != ref || configs[1].AgentRuntime != sandboxpkg.RuntimeNative {
		t.Fatalf("custom image package = %+v", configs)
	}
	if view.Record.SandboxBaseImage != ref {
		t.Fatalf("custom image record = %+v", view.Record)
	}
}

func TestManagedLiteCreateVerifiesTheNativeAgentImage(t *testing.T) {
	for _, test := range []struct {
		name, image string
		opts        CreateOptions
	}{
		{name: "default", image: sandboxpkg.DefaultSandboxBaseImage, opts: CreateOptions{Lite: true}},
		{name: "tag", image: sandboxpkg.AgentImageForTag("v1.2.3"), opts: CreateOptions{Lite: true, BaseTag: "v1.2.3"}},
		{name: "custom image", image: "registry.example/team/agent:v1", opts: CreateOptions{Lite: true, AgentImage: "registry.example/team/agent:v1"}},
		{name: "AWS", image: sandboxpkg.AWSSandboxBaseImage, opts: CreateOptions{Lite: true, AWS: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var configs []sandboxpkg.PackageConfig
			p := &verifiedPackages{digest: test.image, fakePackages: fakePackages{configs: &configs}}
			manager, _, _ := verificationManager(t, p)
			test.opts.PullPolicy = sandboxpkg.PullPolicyNever
			view, err := manager.CreateManaged(t.Context(), test.opts)
			if err != nil {
				t.Fatal(err)
			}
			if p.calls != 1 || p.image != test.image {
				t.Fatalf("verification = %d, %q", p.calls, p.image)
			}
			if configs[0].AgentRuntime != sandboxpkg.RuntimeNative || !view.Record.Lite || view.Record.AgentRuntime != sandboxpkg.RuntimeNative {
				t.Fatalf("lite create = %v, %+v", configs, view.Record)
			}
		})
	}
}

func TestManagedCreateKeepsCodexSignatureScope(t *testing.T) {
	for _, test := range []struct {
		name string
		opts CreateOptions
	}{
		{name: "codex", opts: CreateOptions{Codex: true}},
		{name: "explicit local Codex image", opts: CreateOptions{Codex: true, AgentImage: sandboxpkg.CodexSandboxBaseImage}},
		{name: "AWS codex", opts: CreateOptions{AWS: true, Codex: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &verifiedPackages{err: errors.New("native verifier must not run")}
			manager, runtime, _ := verificationManager(t, p)
			view, err := manager.CreateManaged(t.Context(), test.opts)
			if err != nil {
				t.Fatal(err)
			}
			if p.calls != 0 || runtime.createID == "" {
				t.Fatalf("legacy/Codex verification/create = %d, %q", p.calls, runtime.createID)
			}
			if view.Record.SandboxBaseImage != selectedBaseImageForCreateOptions(test.opts) {
				t.Fatalf("legacy/Codex image = %q", view.Record.SandboxBaseImage)
			}
		})
	}
}
