<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved. -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Artifact inventories

License texts are stored once in the [shared license collection](../licenses/).
These directories retain evidence about the inspected artifacts:

- [Controller archives](controllers/FULL_RELEASE_REVIEW.md): the historical
  services v0.1.0 archives, component records, source references, and open review
  items. Original archive names remain part of the evidence.
- [Agent image additions](agent-image/README.md): the inspected Ubuntu 24.04
  images, added packages, platform evidence, and source-delivery records.

Retained-file paths in JSON and CSV records are relative to the repository root.
Original paths inside source archives, containers, and executables are preserved.
Two records may point to the same shared notice when their bytes match. Different
notice contents remain separate.

The [shared summary](../licenses/SUMMARY.csv) combines the component records and
retained license references. Its Component and Scope columns retain the
distinction between artifact-derived components, source references, Go modules,
documentation packages, and additional license references. A source-reference record is
not evidence that a component ships in a binary.
