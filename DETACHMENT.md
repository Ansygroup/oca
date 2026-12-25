# Detachment from NVIDIA — status

OCA is a detached fork of NVIDIA/NOCA (Apache-2.0). `LICENSE`,
`NOTICE`, third-party notices and per-file copyright headers stay
verbatim; detachment is branding, registries, endpoints and
dependencies — not attribution. Nothing is ever pushed, PR'd or
commented upstream to NVIDIA.

Origin: https://github.com/NVIDIA/NOCA at commit
0807956d52a0da2664259973ceb5d1e9122dd00f (2026-12-23).

## Done

- Go module `ansy/oca`; agent image namespace `ghcr.io/ansygroup/oca`
  (placeholder, nothing published); base image
  `docker.io/library/ubuntu:24.04` (own digest pin still TODO).
- NVIDIA telemetry upload policy removed from the sandbox policy.
- NVIDIA marketing assets (demo videos, whitepaper, demo photo)
  removed.
- Apple-style dashboard UI; agent cursor overlay layer.
- CLI renamed to `oca`, config directory `~/.oca` (legacy `~/.noca`
  read as fallback).
- Model provider types `nvidia` and `nvcf` removed, including the
  default `integrate.api.nvidia.com` endpoint and `NVIDIA_API_KEY`
  defaults. The `parser` capability runs on `openai`/`local` with an
  explicit base URL. Remaining `NVIDIA_API_KEY` strings are the
  variable name the NeMo Guardrails container itself expects inside
  the container, plus tests asserting the secret is not leaked.
- Internal identifiers renamed: `oca_agent` package, `oca-agent`,
  `oca-cli` skill, `OCA_*` environment variables (legacy `NOCA_*`
  copied at startup), `oca/…` route names, sandbox paths. The 61
  tombstone stubs at the old file paths have been removed from the
  source tree. See `docs/oca-migration.md`.
- OpenShell runtime contact cut: OCA never downloads OpenShell
  binaries and never pulls the supervisor image from NVIDIA.
  Operators supply OpenShell v0.1.4 binaries and a digest-pinned
  supervisor image from their own registry; see
  `docs/openshell-operator.md` and the offline tooling in
  `scripts/openshell/`. The openshell package has no network code.

## Remaining coupling, honestly

1. **OpenShell itself.** OCA still runs the agent inside OpenShell
   (design, protocol, `host.openshell.internal`, policy format) —
   it just no longer fetches it from NVIDIA. Building and publishing
   our own OpenShell binaries and supervisor image is future work;
   until then operators supply them, and where an operator obtains
   them is the operator's choice.
2. **Workflows.** The 12 `.github/workflows/*` files still reference
   the old project and cannot be written by the GitHub App used for
   pushes; they are not present on the public repository and must be
   rewritten or deleted by the owner before CI is enabled there.
3. **History and docs.** `CHANGELOG.md`, security assessments and
   the paper citation still describe the NVIDIA project; they are
   kept as history. Hosted docs were updated for the provider and
   OpenShell changes but have not had a full rewrite.
4. **Binary assets and stub cleanup on GitHub.** Snapshot pushes
   cannot carry binary files or deletions, so renamed PNG/MP4 assets
   exist locally but are not on the public repository, and the 61
   removed tombstone stubs still exist there until they are deleted
   through a deletion-capable route (the GitHub `delete_file` tool,
   one file per call, or a direct `git rm` push by the owner).
