// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxcfg"
	"ansy/oca/internal/sandboxpkg"
)

type managedSandboxCreation struct {
	manager           *Manager
	opts              CreateOptions
	now               time.Time
	id                string
	pkg               sandboxpkg.ExtractedPackage
	compat            openshell.Compatibility
	registrySession   sandboxpkg.RegistrySession
	registryPrepared  bool
	record            Record
	recovery          sandboxCreationRecovery
	creationComplete  bool
	result            openshell.Result
	identity          createdSandbox
	verifiedBaseImage string
}

func newManagedSandboxCreation(manager *Manager, opts CreateOptions) *managedSandboxCreation {
	return &managedSandboxCreation{manager: manager, opts: opts}
}

func (c *managedSandboxCreation) run(ctx context.Context) (view View, returnErr error) {
	defer func() {
		if c.registryPrepared {
			c.cleanupRegistrySession()
		}
	}()
	if err := c.initialize(ctx); err != nil {
		return View{}, err
	}
	if err := c.prepareCreationIntent(); err != nil {
		return View{}, err
	}
	if err := c.saveCreationIntent(); err != nil {
		return View{}, err
	}
	defer func() {
		if returnErr == nil || c.creationComplete {
			return
		}
		if cleanupErr := c.manager.rollbackFailedSandboxCreation(c.recovery); cleanupErr != nil {
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()

	if err := c.createAndValidate(ctx); err != nil {
		return View{}, err
	}
	if err := c.recordCreatedIdentity(); err != nil {
		return View{}, err
	}
	if err := c.verifyCreatedIdentity(ctx); err != nil {
		return View{}, err
	}
	c.synchronizeLocalMCP(ctx)
	c.configureParser(ctx)
	return c.saveFinalMetadata()
}

func (c *managedSandboxCreation) initialize(ctx context.Context) error {
	if err := sandboxpkg.ValidateAgentImageOptions(c.opts.AgentImage, c.opts.BaseTag, c.opts.Codex); err != nil {
		return err
	}
	if c.opts.Codex && (c.opts.Lite || c.opts.Parser) {
		return errors.New("lite mode and the screenshot parser are not supported for Codex sandboxes")
	}
	pullPolicy, err := sandboxpkg.ParsePullPolicy(string(c.opts.PullPolicy))
	if err != nil {
		return err
	}
	c.opts.PullPolicy = pullPolicy
	c.manager.printf("  [progress] ensuring OpenShell binary is available\n")
	if _, err := c.manager.Runtime.EnsureBinary(ctx); err != nil {
		return err
	}
	c.manager.printf("  [progress] OpenShell binary is available\n")
	c.now = c.manager.Now()
	if err := c.allocateSandbox(); err != nil {
		return err
	}
	if err := c.extractSandboxPackage(); err != nil {
		return err
	}
	if err := c.validatePackageCompatibility(); err != nil {
		return err
	}
	if err := c.prepareRegistryAccess(ctx); err != nil {
		return err
	}
	return c.verifyAgentBaseImage(ctx)
}

func (c *managedSandboxCreation) verifyAgentBaseImage(ctx context.Context) error {
	image := selectedBaseImageForCreateOptions(c.opts)
	if agentRuntimeForCreateOptions(c.opts) != sandboxpkg.RuntimeNative {
		return nil
	}
	if c.opts.SkipImageVerification {
		c.manager.printf("  [progress] skipping agent image signature verification (--skip-image-verification)\n")
		return nil
	}
	verifier, ok := c.manager.Packages.(interface {
		VerifyBaseImage(context.Context, string, map[string]string) (string, error)
	})
	if !ok {
		return errors.New("sandbox package manager cannot verify agent image signatures")
	}
	verified, err := verifier.VerifyBaseImage(ctx, image, c.registrySession.Env())
	if err != nil {
		return err
	}
	c.verifiedBaseImage = verified
	// Rebuild the small embedded package with an immutable FROM reference. The
	// unverified tag is never passed to OpenShell's Docker build.
	if verified != image {
		pkg, err := c.manager.Packages.EnsureExtracted(sandboxpkg.PackageConfig{
			BaseImage: verified, SandboxName: c.id, AgentRuntime: sandboxpkg.RuntimeNative,
		})
		if err != nil {
			return err
		}
		c.pkg = pkg
	}
	return nil
}

func (c *managedSandboxCreation) allocateSandbox() error {
	c.manager.printf("  [progress] allocating sandbox name\n")
	id, err := c.manager.allocateID(c.opts.Name)
	if err != nil {
		return err
	}
	c.id = id
	c.manager.printf("  [progress] allocated sandbox name %s\n", c.id)
	return nil
}

func (c *managedSandboxCreation) extractSandboxPackage() error {
	c.manager.printf("  [progress] extracting embedded sandbox package\n")
	pkg, err := c.manager.Packages.EnsureExtracted(sandboxpkg.PackageConfig{
		BaseImage:    baseImageForCreateOptions(c.opts),
		SandboxName:  c.id,
		AgentRuntime: agentRuntimeForCreateOptions(c.opts),
	})
	if err != nil {
		return err
	}
	c.pkg = pkg
	c.manager.printf("  [progress] sandbox package ready at %s\n", c.pkg.Path)
	return nil
}

func (c *managedSandboxCreation) validatePackageCompatibility() error {
	c.compat = c.manager.Runtime.CurrentCompatibility()
	c.manager.printf("  [progress] validating sandbox package compatibility\n")
	if c.compat.SandboxPackage != "" && c.compat.SandboxPackage != c.pkg.Name {
		return fmt.Errorf("embedded sandbox package %q did not match compatibility manifest package %q", c.pkg.Name, c.compat.SandboxPackage)
	}
	return nil
}

func (c *managedSandboxCreation) prepareRegistryAccess(ctx context.Context) error {
	if c.opts.AWS && strings.TrimSpace(c.opts.AgentImage) == "" {
		c.manager.printf("  [progress] AWS environment detected; using local sandbox base image %s\n", baseImageForCreateOptions(c.opts))
		return nil
	}
	if c.manager.RegistryPreparer == nil {
		return nil
	}
	baseImage := baseImageForCreateOptions(c.opts)
	if baseImage == "" {
		baseImage = sandboxpkg.DefaultSandboxBaseImage
	}
	c.manager.printf("  [progress] preparing registry access\n")
	session, err := c.manager.RegistryPreparer.PrepareRegistryForImage(ctx, baseImage, c.opts.PullPolicy)
	if err != nil {
		return err
	}
	c.registrySession = session
	c.registryPrepared = true
	c.manager.printf("  [progress] sandbox base image ready\n")
	return nil
}

func (c *managedSandboxCreation) cleanupRegistrySession() {
	c.manager.printf("  [progress] cleaning temporary Docker auth config\n")
	_ = c.registrySession.Cleanup()
}

func (c *managedSandboxCreation) prepareCreationIntent() error {
	c.manager.printf("  [progress] creating OpenShell sandbox %s\n", c.id)
	installationID, err := InstallationID()
	if err != nil {
		return err
	}
	gatewayName, gatewayEndpoint, err := c.manager.activeGatewayIdentity()
	if err != nil {
		return fmt.Errorf("prepare created sandbox gateway binding: %w", err)
	}
	if _, ok := c.manager.Runtime.(sandboxOwnedCreator); !ok {
		return errors.New("sandbox runtime cannot create a sandbox with immutable ownership labels")
	}
	c.record = c.creationIntentRecord(installationID, gatewayName, gatewayEndpoint)
	return nil
}

func (c *managedSandboxCreation) creationIntentRecord(installationID, gatewayName, gatewayEndpoint string) Record {
	return Record{
		ID:                 c.id,
		Mode:               "managed",
		CreatedAt:          c.now,
		UpdatedAt:          c.now,
		NOCAVersion:        c.compat.NOCAVersion,
		OpenShellVersion:   c.compat.OpenShellVersion,
		SandboxPackage:     c.pkg.Name,
		SandboxPackageHash: c.pkg.Hash,
		SandboxBaseImage:   c.recordedBaseImage(),
		HostPlatform:       platformForCompat(c.compat),
		State:              "creating",
		LastRefreshAt:      c.now,
		AgentRuntime:       agentRuntimeForCreateOptions(c.opts),
		ParserEnabled:      c.opts.Parser,
		Lite:               c.opts.Lite,
		Workspace:          "default",
		GatewayName:        gatewayName,
		GatewayEndpoint:    gatewayEndpoint,
		InstallationID:     installationID,
		OwnershipLabels:    OwnershipLabelSnapshot{ManagedBy: ManagedByValue, InstallationID: installationID},

		ImageVerificationSkipped: c.opts.SkipImageVerification && agentRuntimeForCreateOptions(c.opts) == sandboxpkg.RuntimeNative,
	}
}

func (c *managedSandboxCreation) recordedBaseImage() string {
	if c.verifiedBaseImage != "" {
		return c.verifiedBaseImage
	}
	return selectedBaseImageForCreateOptions(c.opts)
}

func (c *managedSandboxCreation) saveCreationIntent() error {
	c.manager.printf("  [progress] saving sandbox creation intent\n")
	if err := c.manager.Store.insertSandbox(c.record); err != nil {
		return fmt.Errorf("save sandbox creation intent: %w", err)
	}
	c.manager.printf("  [progress] sandbox creation intent saved\n")
	c.recovery = sandboxCreationRecovery{record: c.record}
	return nil
}

func (c *managedSandboxCreation) createAndValidate(ctx context.Context) error {
	labels := map[string]string{ManagedByLabel: ManagedByValue, InstallationLabel: c.record.InstallationID}
	result, createErr := c.manager.createOwnedSandbox(ctx, c.id, c.pkg.Path, c.registrySession.Env(), labels)
	c.result = result
	c.recovery.createSucceeded = createErr == nil
	identity, structured := parseCreatedSandbox(result.Stdout)
	c.identity = identity
	if structured && validateOwnedSandboxIdentity(identity, c.record) == nil {
		c.recovery.provenObjectID = identity.ID
	}
	if createErr != nil {
		return &OpenShellError{Err: createErr, Output: combineOpenShellOutput(result)}
	}
	c.manager.printf("  [progress] sandbox create returned\n")
	if !structured {
		return errors.New("OpenShell sandbox create did not return a structured JSON identity")
	}
	if err := validateOwnedSandboxIdentity(identity, c.record); err != nil || !strings.EqualFold(identity.Phase, "ready") {
		return errors.New("OpenShell sandbox create returned an invalid Ready identity")
	}
	return nil
}

func (c *managedSandboxCreation) recordCreatedIdentity() error {
	_, err := c.manager.Store.updateSandboxGeneration(c.record, func(current *Record) error {
		current.OpenShellObjectID = c.identity.ID
		current.Workspace = c.identity.Workspace
		current.UpdatedAt = c.now
		return nil
	})
	if err != nil {
		return fmt.Errorf("record created sandbox identity: %w", err)
	}
	return nil
}

func (c *managedSandboxCreation) verifyCreatedIdentity(ctx context.Context) error {
	verified, err := c.manager.Runtime.Run(ctx, "--workspace", c.identity.Workspace, "sandbox", "get", c.id, "--output", "json")
	if err != nil {
		return fmt.Errorf("verify created sandbox: %w", err)
	}
	readback, ok := parseCreatedSandbox(verified.Stdout)
	if !ok || validateOwnedSandboxIdentity(readback, c.record) != nil || readback.ID != c.identity.ID || !strings.EqualFold(readback.Phase, "ready") {
		return errors.New("created sandbox identity changed before local registration")
	}
	return nil
}

func (c *managedSandboxCreation) synchronizeLocalMCP(ctx context.Context) {
	c.manager.printf("  synchronizing local MCP policy and discovery\n")
	if err := c.manager.SyncLocalMCP(ctx, c.id); err != nil {
		c.manager.printf("  [warning] local MCP synchronization failed: %v\n", err)
	} else {
		c.manager.printf("  local MCP policy and discovery synchronized\n")
	}
}

func (c *managedSandboxCreation) configureParser(ctx context.Context) {
	if !c.opts.Parser {
		return
	}
	c.manager.printf("  [progress] enabling parser in sandbox config\n")
	if err := sandboxcfg.SetSandboxParserEnabled(ctx, c.manager.Runtime, c.id, true); err != nil {
		c.record.ParserEnabled = false
		c.manager.printf("  [progress] parser requested but could not be enabled in sandbox config; recording parser=false: %v\n", err)
	} else {
		c.manager.printf("  [progress] parser enabled in sandbox config\n")
	}
}

func (c *managedSandboxCreation) saveFinalMetadata() (View, error) {
	c.manager.printf("  [progress] saving sandbox metadata\n")
	finalRecord, err := c.manager.Store.updateSandboxGeneration(c.record, func(current *Record) error {
		current.OpenShellObjectID = c.identity.ID
		current.Workspace = c.identity.Workspace
		current.State = "ready"
		current.ParserEnabled = c.record.ParserEnabled
		current.UpdatedAt = c.now
		current.LastRefreshAt = c.now
		return nil
	})
	if err != nil {
		return View{}, fmt.Errorf("save sandbox metadata: %w", err)
	}
	c.creationComplete = true
	c.manager.printf("  [progress] sandbox metadata saved\n")
	return View{Record: finalRecord, OpenShellOutput: strings.TrimSpace(c.result.Stdout)}, nil
}
