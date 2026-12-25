<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
     SPDX-License-Identifier: Apache-2.0 -->

# OCA rename migration

OCA was detached from NVIDIA's NOCA (Apache-2.0; LICENSE, NOTICE and
copyright headers are unchanged). The internal identifiers were renamed
in one batch. This page is the compatibility contract for operators
upgrading an existing install.

## What changed

| Before | After |
| --- | --- |
| CLI `noca` | `oca` |
| Config directory `~/.noca` | `~/.oca` |
| Python package `noca_agent`, distribution `noca-agent` | `oca_agent`, `oca-agent` |
| Skill `noca-cli` | `oca-cli` |
| Environment variables `NOCA_*` | `OCA_*` |
| Router route names `noca/general`, `noca/planning`, `noca/parser` | `oca/general`, `oca/planning`, `oca/parser` |
| Sandbox paths `/sandbox/.noca`, `/app/.noca_runs` | `/sandbox/.oca`, `/app/.oca_runs` |
| Guardrails container label `com.noca.component` | `com.oca.component` |
| Model provider types `nvidia`, `nvcf` | removed; use `openai`, `anthropic`, or `local` with an explicit base URL. The `parser` capability now runs on `openai`/`local` with an explicit complete function POST URL |

Old file paths (for example `agent/src/noca_agent/…`) have been
removed from the source tree; nothing in OCA references them. Code
that still imports `noca_agent` or calls the old helper paths must
switch to the `oca` names — there is no compatibility shim.

## What still works without changes

- **Config directory:** if only `~/.noca` exists, OCA reads it. Move
  it to `~/.oca` when convenient; the fallback is not permanent.
- **Environment variables:** at startup the CLI, the agent package and
  the controller services copy any `NOCA_*` variable to its `OCA_*`
  name when the new name is unset. The new name always wins. Update
  unit files and shell profiles to `OCA_*`; the copy is a migration
  aid, not a permanent alias. `NOCA_CREDENTIAL_ROOT` is read the same
  way.
- **Installed skill:** installing `oca-cli` removes a previously
  installed `noca-cli` skill directory next to it, and uninstalling
  removes both.

## What needs a manual step

- **Provider configs** with type `nvidia` or `nvcf` fail validation.
  Recreate them as `openai`/`anthropic`/`local` with an explicit
  `--base-url` and key environment variable. There is no default
  NVIDIA endpoint anymore.
- **Router route names** in saved configs: rename `noca/…` routes to
  `oca/…` (or recreate the providers); old names are not aliased.
- **Running sandboxes and tasks** created before the rename keep
  their old in-sandbox paths; finish or destroy them before
  upgrading, because new tasks use `/sandbox/.oca` and
  `/app/.oca_runs` and will not resume state from the old paths.
- **Guardrails container** created before the rename carries the old
  label and is not recognised as OCA's; stop and remove it once
  (`oca guardrail stop`, then remove the container), then start it
  again.
- **Stored records** written before the rename use `noca_version`
  fields; new code writes `oca_version`. Old records still load, the
  version field simply reads as empty until rewritten.
- **Scripts and wrappers** that call `noca`, `noca-agent`, or the
  `3p_agents/codex/bin/noca-*` helpers must switch to the `oca`
  names; the old helper paths no longer exist.

## OpenShell is operator-supplied

OCA does not download OpenShell and does not pull its supervisor image
from NVIDIA. Before the first sandbox or gateway start, install
OpenShell **v0.1.4** yourself (exactly that version; other versions
are rejected) and tell OCA where it is:

- `OCA_OPENSHELL_BIN` — the `openshell` CLI (or place it in
  `~/.local/bin` or on PATH for discovery).
- `OCA_OPENSHELL_GATEWAY_BIN` — `openshell-gateway` (discovery in
  `~/.local/bin` / PATH also works).
- `OCA_OPENSHELL_SANDBOX_BIN` — the Linux `openshell-sandbox`
  supervisor binary for your Docker architecture. On macOS it cannot
  be executed on the host, so its version cannot be probed there; OCA
  pins it by recorded SHA-256 instead. That is a real limit: verify
  the binary's provenance yourself before pointing OCA at it.
- `OCA_OPENSHELL_SUPERVISOR_IMAGE` — a digest-pinned supervisor image
  (`name@sha256:<digest>`) in a registry you control. Images in
  `ghcr.io/nvidia/` are refused. OCA ships no default because it
  publishes no supervisor image of its own yet; building or mirroring
  one is the operator's step until OCA publishes its own.

The pre-detachment `NEMOCLAW_OPENSHELL_*_BIN` spellings are still read
as a fallback. An explicitly set variable that points at a missing or
wrong-version binary is a hard error, never a silent fallthrough.

Step-by-step operator instructions, including building the supervisor
image from your own OpenShell source checkout and verifying every
component offline before the first start, are in
`docs/openshell-operator.md` (tooling in `scripts/openshell/`).

Upgrading an existing install:

- A binary previously downloaded into `~/.oca/openshell/…` is **not**
  reused silently. Point the matching `OCA_OPENSHELL_*_BIN` variable
  at that file to adopt it explicitly, or install OpenShell yourself
  and point at that instead.
- A gateway created before detachment records NVIDIA's supervisor
  image and is refused by the new validation, including for destroy.
  Destroy it with the previous OCA version first, then recreate it
  with `OCA_OPENSHELL_SUPERVISOR_IMAGE` set. Sandboxes inside it are
  recreated with the gateway.
- New launchd services are created as `com.oca.openshell.…`;
  pre-detachment `com.nvidia.oca.openshell.…` services are still
  recognised when inspecting, so they can be seen and destroyed.
