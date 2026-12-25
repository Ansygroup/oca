# Detachment from NVIDIA — private working copy

Status: batch 1 done 2026-12-25. Local only. Nothing here is pushed,
published, or sent upstream. This copy has no git remote to NVIDIA, so
modifications cannot go to them.

## Origin and licence (unchanged, by law)

- Source: https://github.com/NVIDIA/NOCA at commit
  0807956d52a0da2664259973ceb5d1e9122dd00f (2026-12-23), downloaded
  2026-12-25 into `../upstream` as a read-only reference.
- Licence: Apache-2.0. `LICENSE`, `NOTICE`, third-party notices and the
  per-file copyright headers (1,199 files) stay verbatim. Detachment is
  branding, registries, endpoints and dependencies — not attribution.
- No upstream code was run, installed, built or tested locally.
  Changes are written from reading only; verification is the owner's
  run or CI on a private repo, later.

## Batch 1 — done (243 files, 591 replacements, mechanical)

- Go module `github.com/NVIDIA/NOCA` -> `ansy/oca` everywhere
  (imports, go.mod, goreleaser ldflags, test repository URL now
  `https://example.invalid/oca-private` placeholder).
- Agent image `ghcr.io/nvidia/noca` -> `ghcr.io/ansygroup/oca`
  (placeholder namespace; nothing published).
- Base image `nvcr.io/nvidia/base/ubuntu:24.04` (pinned digest) ->
  `docker.io/library/ubuntu:24.04`. TODO: pin our own digest once we
  build the image ourselves.
- Product name in README/pyproject/SVG titles:
  "NVIDIA-Labs Open Computer Agent (NOCA)" -> "Open Computer Agent
  (OCA)". Working name only; rename is a later find/replace.

## Remaining coupling, in order of depth

1. **OpenShell sandbox** (118 files, ~1,700 mentions): the agent runs
   inside NVIDIA OpenShell; the CLI pulls
   `ghcr.io/nvidia/openshell/supervisor` at runtime
   (`internal/openshell/runtime.go`, `compatibility.json`) and OpenShell
   releases. This is the real detachment work: fork/build OpenShell
   ourselves under our registry, or replace the sandbox layer.
   Renaming the image string alone would break it, so it stays until
   that decision.
2. **`nvidia` model provider type**: default endpoint
   `integrate.api.nvidia.com` + `NVIDIA_API_KEY` (18 files). Only used
   if that provider is chosen; remove the provider type in a later
   batch with its config parsing and tests.
3. **Identifiers**: Python package `noca_agent`, `NOCA_*` env vars,
   CLI name `noca`, image/skill names. Mechanical rename batch later;
   env vars are a breaking change for existing configs, so they need a
   migration note.
4. **GitHub workflows** (12): inert locally; release/publish/docs
   workflows point at NVIDIA registries and must be rewritten or
   deleted before this ever lands in a private repo.
5. **Docs and history**: hosted_docs, whitepaper, CHANGELOG and
   security assessments still describe the NVIDIA project; rewrite or
   drop when the product direction is set. Copyright headers stay.

## Rules for this copy

- Never push, PR, issue or comment upstream to NVIDIA.
- Never run this code locally; reading and text edits only.
- Keep LICENSE/NOTICE/attribution verbatim in every batch.
