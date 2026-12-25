<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
     SPDX-License-Identifier: Apache-2.0 -->

# Operator OpenShell tooling

OCA never downloads OpenShell and never pulls its supervisor image
from NVIDIA. These offline tools help an operator supply OpenShell
v0.1.4 themselves; the full guide is `docs/openshell-operator.md`.

- `verify_operator_openshell.py` — verify the three binaries (exact
  v0.1.4 version probe, SHA-256, optional checksums file) and the
  digest-pinned, non-NVIDIA supervisor image before first start.
  No network, fail closed. Tests:
  `python3 -m unittest scripts/openshell/test_verify_operator_openshell.py`
  (synthetic stand-in binaries only; they are not OpenShell).
- `build_supervisor_image.sh` — local `docker build` of the supervisor
  image from an operator-supplied OpenShell source checkout. Refuses
  `ghcr.io/nvidia/…`, never pushes, never signs; `--dry-run` prints
  the command.
