// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package security provides the agent image verification trust anchor.
package security

// Blank import enables embedding the public verification key in the CLI.
import _ "embed"

//go:embed cosign.pub
var agentPublicKey string

// AgentPublicKey returns the trusted public key, independent of the current
// directory and of files downloaded from a container registry.
func AgentPublicKey() string { return agentPublicKey }
