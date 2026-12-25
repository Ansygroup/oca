<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved. -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Shared third-party licenses

This collection holds licenses, notices, attributions, and patent files for the
CLI, controllers, agent image, and documentation. Files are grouped by ecosystem
and package version. Artifact inventories are kept under
[third_party/inventories](../inventories/).

Directory names replace characters that Windows does not allow in file paths.
Inventory version fields retain the original package versions, including Debian
epoch separators such as `1:9.6p1-3ubuntu13.20`.

| Path | Content |
| --- | --- |
| [go/](go/) | Go module notices, using the module path and version. Includes declared dependencies and exact-version license references. |
| [go-stdlib/](go-stdlib/) | Go toolchain licenses, patent grants, and incorporated-code notices. |
| [`npm/`](npm/README.md) | Upstream license files and bundled notices for documentation dependencies, with a coverage table for all 11 current lockfile entries. BAML’s wrapper license conflict and the native packages’ missing license texts are documented explicitly. |
| [python/](python/) | Python distribution notices, source references, wheel notices, and embedded-package evidence from controller archives and agent images. |
| [rust/](rust/) | Rust crate notices, source declarations, and matching Cargo lock references. Reference directories retain their optional, build, test, or other-target scope in the inventories. |
| [native/](native/) | Native library, compiler/runtime, data, and operating-system component notices. |
| [ubuntu/](ubuntu/) | Versioned Ubuntu package copyright notices captured from agent image additions. Per-file license terms retain their original scope. |
| [common/ubuntu/](common/ubuntu/) | Standard license texts referenced by the captured Ubuntu copyright files. |
| [vendor/](vendor/) | Notices for vendored browser code and locally patched dependencies. |

[SUMMARY.csv](SUMMARY.csv) combines package names, versions, licenses, file
locations, components, platforms, and evidence scope.
[LICENSE_SOURCES.json](LICENSE_SOURCES.json) records retained-file hashes and
links each shared file to its source records. Identical copies share one file;
differing notices remain separate. Upstream notice text is retained without
changes.

## Inventories and distribution scope

- [Controller archive review](../inventories/controllers/FULL_RELEASE_REVIEW.md)
  retains the historical services v0.1.0 inventory, archive hashes, original
  member paths, source references, and open review items.
- [Agent image review](../inventories/agent-image/README.md) retains the inspected
  Ubuntu 24.04 image identities, platform evidence, added-package inventory, and
  source-delivery records. Unchanged approved-base packages are excluded from
  its additions inventory.
- [CLI dependency inventory](../../THIRD_PARTY_DEPENDENCIES.csv) and
  [documentation inventory](../../THIRD_PARTY_NPM_DEPENDENCIES.csv) describe their
  own dependency graphs. Runtime inclusion can depend on the target platform.
  Documentation package executables are not included in CLI release archives,
  but the collected notice records are. See
  [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md) for distribution scope.

Sharing a notice does not merge the product or platform evidence. A source-lock
reference does not establish that the crate ships in a binary. Inventory rows
can reference an unresolved binary version while retaining notices for a known
reference version. The Scope column records these limits. This collection does
not provide OSRB approval or replace source-delivery obligations.

Standalone agent builds retain the supplemental license inputs required to
package the wheel and validate the image's SPDX definitions under
`agent/third_party/`. The shared inventories link to the corresponding notices
in this collection. Build inputs and delivered wheel notices remain part of
those artifacts.
