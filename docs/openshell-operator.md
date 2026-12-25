<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
     SPDX-License-Identifier: Apache-2.0 -->

# OpenShell operator guide

OCA runs its agent sandboxes inside OpenShell, but OCA does not
download OpenShell and does not pull its supervisor image from NVIDIA.
The operator supplies every OpenShell component, pinned to exactly
**v0.1.4**; any other version is rejected. OCA publishes no OpenShell
binaries and no supervisor image of its own yet, so this page is the
complete path from "nothing installed" to a gateway that starts.

Supported hosts: Linux amd64, Linux arm64, macOS arm64. The sandbox
supervisor binary is always a Linux binary matching the Docker
daemon's architecture, which on macOS can differ from the host.

## What you must supply

| Component | Environment variable | Notes |
| --- | --- | --- |
| `openshell` CLI | `OCA_OPENSHELL_BIN` | Or place it in `~/.local/bin`, `$XDG_BIN_HOME` or on `PATH` for discovery |
| `openshell-gateway` | `OCA_OPENSHELL_GATEWAY_BIN` | Same discovery as the CLI |
| `openshell-sandbox` (Linux) | `OCA_OPENSHELL_SANDBOX_BIN` | Must match the Docker architecture; see the macOS limit below |
| Supervisor image | `OCA_OPENSHELL_SUPERVISOR_IMAGE` | Digest-pinned `name@sha256:<digest>` in a registry you control; `ghcr.io/nvidia/…` is refused |

Rules that apply to all of them:

- An explicitly set variable must be an **absolute path** to an
  executable file. A set-but-unusable variable is a hard error, never
  a silent fallthrough to another binary.
- The CLI and gateway must report exactly `0.1.4` as the last field of
  `--version` output (an optional leading `v` is accepted). The
  sandbox binary is probed the same way when it can execute on the
  host (Linux, matching architecture).
- **macOS limit:** the Linux sandbox binary cannot execute on the
  host, so its version cannot be probed there. OCA pins it by recorded
  SHA-256 instead. That proves the file did not change after you
  pointed OCA at it; it does not prove what the file is. Verify its
  provenance yourself before trusting it.
- A binary left in `~/.oca/openshell/…` by a pre-detachment download
  is never reused silently. Point the matching variable at that file
  to adopt it explicitly, or install OpenShell yourself instead.
- The pre-detachment `NEMOCLAW_OPENSHELL_*_BIN` spellings are still
  read as a fallback. The new names win.

## Step 1 — obtain OpenShell v0.1.4 yourself

OCA deliberately has no download URL for OpenShell. Obtain the three
binaries for your platform from a source you trust, or build them from
an OpenShell source checkout you obtained yourself, following that
project's own build instructions. This repository contains no
OpenShell source, so it cannot build the binaries for you.

Keep the checksums that came with your binaries if you have them; the
verifier in step 3 can enforce them.

## Step 2 — build or mirror the supervisor image

The gateway records the supervisor image in its configuration and the
sandbox supervisor runs from it, so the image must be the v0.1.4
supervisor for the Docker architecture, in a registry you control.

From your own OpenShell source checkout (its supervisor Dockerfile):

```sh
scripts/openshell/build_supervisor_image.sh \
  --context /path/to/openshell-checkout \
  --dockerfile /path/to/openshell-checkout/<supervisor Dockerfile> \
  --image ghcr.io/<your-org>/openshell-supervisor:v0.1.4 \
  --arch amd64        # or arm64, matching your Docker daemon
```

The script only runs a local `docker build`. It refuses
`ghcr.io/nvidia/…` targets, never pushes and never signs. Add
`--dry-run` to print the exact command without running it.

Then, as your own explicit steps:

```sh
docker push ghcr.io/<your-org>/openshell-supervisor:v0.1.4
docker buildx imagetools inspect ghcr.io/<your-org>/openshell-supervisor:v0.1.4
```

Take the `sha256:` digest from the inspect output. OCA accepts only
the digest-pinned form, never a bare tag, so what runs is exactly
what you inspected:

```sh
export OCA_OPENSHELL_SUPERVISOR_IMAGE=ghcr.io/<your-org>/openshell-supervisor@sha256:<digest>
```

Mirroring an existing supervisor image into your registry instead of
building one is equivalent, as long as the digest you pin is the
v0.1.4 supervisor for your Docker architecture and the reference is
outside `ghcr.io/nvidia/`.

## Step 3 — verify everything offline before starting

```sh
export OCA_OPENSHELL_BIN=/absolute/path/to/openshell
export OCA_OPENSHELL_GATEWAY_BIN=/absolute/path/to/openshell-gateway
export OCA_OPENSHELL_SANDBOX_BIN=/absolute/path/to/openshell-sandbox
export OCA_OPENSHELL_SUPERVISOR_IMAGE=<name>@sha256:<digest>

python3 scripts/openshell/verify_operator_openshell.py \
  --checksums /path/to/checksums.txt \
  --write-manifest openshell-manifest.json \
  --write-env openshell.env
```

The verifier mirrors OCA's own checks (`internal/openshell/runtime.go`)
and makes no network requests: absolute executable paths, exact
v0.1.4 version probes, SHA-256 of every binary (compared against your
checksums file when given), and the digest-pinned, non-NVIDIA image
rule. It exits non-zero and lists every failure if anything is wrong,
and writes nothing in that case. On macOS pass
`--docker-arch amd64|arm64` for your Docker daemon; the sandbox
binary is then hash-pinned with an explicit warning that its version
was not probed.

Keep `openshell-manifest.json`: it records the exact paths and hashes
you verified, so a later change to any binary is detectable by
re-running the verifier against the same checksums.

## Step 4 — start the gateway

With the four variables set (or `source openshell.env`), start OCA's
gateway as usual. OCA re-checks the same conditions itself and fails
closed with the same messages if anything has changed since step 3.

Upgrading an existing install: a gateway created before detachment
records NVIDIA's supervisor image and is refused by the new
validation, including for destroy. Destroy it with the previous OCA
version first, then recreate it with
`OCA_OPENSHELL_SUPERVISOR_IMAGE` set. Sandboxes inside it are
recreated with the gateway. See `docs/oca-migration.md`.

## What is not provided yet

- No OCA-published OpenShell binaries or supervisor image; until that
  exists, obtaining and building them is the operator's step, and
  where an operator obtains them is the operator's choice.
- No signature verification of operator binaries beyond the optional
  checksums file you supply. The version probe and hash pinning above
  are the whole contract.
