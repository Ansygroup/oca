# Services v0.1.0 package licenses

This collection extends the [original ten-finding review](README.md) to the
packages identified in all three Services v0.1.0 release archives. It contains
257 component/version records and 264 additional Rust source-reference records.
The new provenance manifest covers 1,459 retained notice and evidence files.
The original 59-file collection is also retained.

License texts are stored in the [shared collection](../../licenses/), grouped
by ecosystem and package version. This directory holds the artifact evidence
and review records. Retained-file paths in the records are relative to the
repository root; source archive members and embedded file paths retain their
original meaning.

## Inventory and notices

| Record | Purpose |
| --- | --- |
| [SUMMARY.csv](SUMMARY.csv) | Combined summary of all 521 component and source-reference records: package, version, licenses, license file locations, and evidence scope. |
| [RELEASE_DEPENDENCIES.csv](RELEASE_DEPENDENCIES.csv) | Package names, binary versions, notice reference versions, license declarations, notice paths, and open review notes. |
| [RELEASE_PACKAGES.json](RELEASE_PACKAGES.json) | Component occurrences, version evidence, source comparisons, retained license files, and supplemental source references. |
| [RELEASE_CONTENTS.json](RELEASE_CONTENTS.json) | Archive and executable hashes, every CArchive member and its hash, embedded metadata, and PYZ module names. Windows paths are also normalized to forward slashes. |
| [RELEASE_COVERAGE.json](RELEASE_COVERAGE.json) | Classification counts for each executable and the result of the coverage check. |
| [RELEASE_LICENSE_SOURCES.json](RELEASE_LICENSE_SOURCES.json) | Public source URLs, source hashes, source members, retained-file hashes, and declared text transformations. |
| [RUST_REFERENCE_DEPENDENCIES.csv](RUST_REFERENCE_DEPENDENCIES.csv) | Supplemental dependencies from the matching Rust standard-library and extension source locks. These include optional, test, and build dependencies; they are not claims that every listed crate ships. |

Summary file locations are relative to the repository root. Multiple paths use
semicolon separators. If only a license declaration or metadata is retained,
the `Scope` column identifies that limit. Unresolved versions stay unresolved;
their notice reference versions appear in `Scope`.

The retained upstream material is under `python/`, `native/`, `rust/`, and
`embedded/`. The original versioned notice directories remain at this directory's
root. Upstream source collections can include notices for optional components
or documentation. The component inventory and its occurrences define what was
identified in the binaries.

| Component category | Records |
| --- | ---: |
| Python packages, including vendored copies and platform version differences | 120 |
| Rust components identified by embedded SBOMs or compiled source markers | 78 |
| Native libraries and their platform variants | 50 |
| Rust standard-library compiler commits | 5 |
| Microsoft Visual C++ runtime versions | 2 |
| PyInstaller bootloader reference | 1 |
| Unicode data | 1 |
| **Total artifact-derived records** | **257** |

## Artifact inspection

The service executables were inspected as data and were not run. CArchive member
payloads and PYZ module tables were read directly. Python code objects were read
or compared with compiled public source, without executing that code. Downloaded
packages were not installed, and their build scripts were not run.

The following counts include repeated packages across executables and platforms.
All 25,207 PYZ module entries and all 721 native-library, extension, and typelib
members have an owner or an explicit service/build/namespace classification.
No entries remain unclassified by these checks. The standard-library ZIP member
lists are also retained in the contents record.

| Archive | Executable | PYZ modules | Native/typelib members |
| --- | --- | ---: | ---: |
| Linux ARM64 | browser-use-service | 5,997 | 107 |
| Linux ARM64 | terminal-use-service | 1,463 | 79 |
| Linux ARM64 | computer-interaction-service | 1,631 | 111 |
| Linux x86-64 | browser-use-service | 5,997 | 107 |
| Linux x86-64 | terminal-use-service | 1,463 | 79 |
| Linux x86-64 | computer-interaction-service | 1,631 | 111 |
| Windows | browser-use-service.exe | 4,831 | 59 |
| Windows | terminal-use-service.exe | 987 | 30 |
| Windows | computer-interaction-service.exe | 1,207 | 38 |

The archive hashes match the original [artifact evidence](ARTIFACT_EVIDENCE.json).
Service and build-provided modules are classified separately. The CLI repository's
Apache-2.0 license does not establish the outbound terms of those separate
service applications.

## Version and license evidence

Embedded distribution metadata and version declarations identify most Python
versions. Exact native-file matches against public wheels also identify CFFI
2.1.1, Jiter 0.18.0, pydantic-core 2.33.2, rpds-py 2026.9.1, pywin32 310,
Hypothesis 6.160.0, and google-re2 1.1.20251105. Wheel and source-archive hashes
were checked against PyPI metadata. Supplemental Rust registry archives were
checked against matching source lockfile checksums.

For 28 Python package records and the bootloader, a binary distribution version
was not directly established. These records use `UNRESOLVED` in `Version` and
keep the candidate notice version in `NoticeReferenceVersion`. Source comparison
results are retained, including partial matches. An unchanged module can occur
in more than one release, so a source match is not treated as an exact version
declaration.

Platform versions are kept separately. For example, the Linux browser service
contains aiohttp 3.14.5, multidict 7.2.1, and OpenAI 2.54.0; the Windows browser
service contains aiohttp 3.12.15, multidict 6.9.1, and OpenAI 1.109.1.

The native collection includes shared OpenSSL 3.5.9 and OpenSSL 4.0.3 identified
by cryptography's embedded SBOM. It also includes GNU Readline 8.1, MouseInfo
0.1.3's GPLv3+ declaration, the PyInstaller exception, LGPL libraries, and the
Microsoft runtime terms. The Windows C++ runtime DLLs report 14.44.35211 and
14.40.33810. The Microsoft license document's visible text was extracted to
plain text; its source XML and the transformation are retained.

Rust root licenses, in-tree copyright metadata, and dependency-lock notices are
retained for the five observed compiler commits. Supplemental source references
cover the standard-library locks and the exact source releases for cryptography,
pydantic-core, Jiter, rpds-py, and Hypothesis. Selecting the actual linked subset
still requires the build's target and feature records.

## Open license records

- **browser-use-sdk:** its 3.12.1 wheel and source archive declare MIT but omit a
  standalone license text. The inspected public SDK source tree also has no
  license file. The release declaration is retained; obtain the applicable
  upstream copyright and permission notice.
- **pymsgbox 1.0.9:** package metadata declares GPLv3+, while the release README
  and source identify a Modified BSD license. Both release declarations and the
  current upstream BSD notice are retained. `License` is `NOASSERTION` until
  this conflict is resolved.
- **MouseInfo 0.1.3 and PyGetWindow 0.0.9:** their archives omit standalone
  license texts. Release declarations and current upstream GPLv3/BSD notices are
  retained. Confirm the reference notices against the release source history.
- **Windows liblzma:** `_lzma.pyd` does not expose its library version. The
  CPython source build configuration names XZ 5.2.5, whose notices are retained
  as a reference. `License` is `NOASSERTION`; the Linux 5.8.4/0BSD result must not
  be applied to this Windows copy without evidence.
- **Windows libffi, Abseil, and the bootloader:** confirm the unreported version,
  LTS patch level, or build version against build records. Reference notices are
  retained and labelled.

The original OSRB decisions, matching distribution sources and patches,
applicable GPL/LGPL source delivery and replacement/relinking rights, and
Microsoft redistribution conditions still need release review. This collection
does not invent approval IDs or close those reviews. Static inspection and
upstream lockfiles do not prove a complete final linker graph.

## Distribution and attribution

This software is based in part on the work of the Independent JPEG Group.

Portions of this software are copyright © 2020 The FreeType Project
(www.freetype.org). All rights reserved.

Preserve the applicable upstream copyright, license, and incorporated-software
notices in this collection. NVIDIA-authored inventories and documentation have
Apache-2.0 sidecars; those sidecars do not relicense upstream material.

Existing CLI release packaging copies the full `third_party` tree. The separate
service archives must also receive the applicable notices, inventory, and source
information through their release process. Changed service archives require
updated checksums and signed manifests. The inspected service archives were not
modified by this repository update.
