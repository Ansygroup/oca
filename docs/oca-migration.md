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

Old file paths (for example `agent/src/noca_agent/…`) remain in the
repository only as tombstone stubs that point at the new location and
fail loudly if imported or executed. They are scheduled for deletion
in a later cleanup; nothing in OCA references them.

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
  names; the old helper paths are stubs that exit with an error.
