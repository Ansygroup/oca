# NOCA services license review

The expanded [Services v0.1.0 package collection](FULL_RELEASE_REVIEW.md) covers
all packages identified by static inspection of the three release archives.
Use [RELEASE_DEPENDENCIES.csv](RELEASE_DEPENDENCIES.csv) for the full inventory.
Use [SUMMARY.csv](SUMMARY.csv) for a combined package, version, license, and
license-file-location summary. Its `Scope` column distinguishes component
records from source references and identifies unresolved versions or notices.
The review below preserves the evidence and open items for the original ten
reported findings.

This collection covers the ten reported license findings for NOCA Services
v0.1.0. It contains upstream license texts, attribution files, and evidence from
the service archives. It is a targeted review, not a complete service SBOM or an
OSRB approval record.

## Inspected artifacts

The review used static inspection of these PyInstaller service archives. The
executables were not run.

- `nemocua-services-linux-arm64-v0.1.0.tar.gz`
- `nemocua-services-linux-x86_64-v0.1.0.tar.gz`
- `nemocua-services-windows-v0.1.0.zip`

See [ARTIFACT_EVIDENCE.json](ARTIFACT_EVIDENCE.json) for archive hashes,
executable hashes, and matching embedded library hashes. The native libraries in
the table below were found in both Linux archives. The Google package was found
in the browser service on all three platforms. The inspected archives have no
top-level license collection.

No scanner SBOM, file-level findings, or existing OSRB bug IDs were available.
Compare the scanner's artifact hash with this evidence before closing a finding.
These files do not change the published service archives.

## Component findings

The license column identifies the observed library or package. A whole source
project can have additional licenses for tools, tests, documentation, or build
files. Preserve the upstream terms in the linked directories.

| Reported component | Observed component and version | License for the observed component | Retained files |
| --- | --- | --- | --- |
| Bzip2 1.0.8 | `libbz2.so.1`, 1.0.8 | `bzip2-1.0.6` | [bzip2@1.0.8](../../licenses/native/bzip2@1.0.8) |
| D-Bus 1.12.20 | `libdbus-1.so.3`, 1.12.20 | `AFL-2.1 OR GPL-2.0-or-later` | [dbus@1.12.20](../../licenses/native/dbus@1.12.20) |
| GNU Compiler Collection 11.5.0 | `libstdc++.so.6`, 11.5.0 | `GPL-3.0-or-later WITH GCC-exception-3.1` | [gcc-runtime@11.5.0](../../licenses/native/gcc-runtime@11.5.0) |
| googleapis/google-cloud-python 2.43.1 | `google-api-core`, 2.43.2 | `Apache-2.0` | [Observed 2.43.2](../../licenses/python/google-api-core@2.43.2); [reference 2.43.1](../../licenses/python/google-api-core@2.43.1) |
| libgcrypt 1.10.0 | `libgcrypt.so.20`, 1.10.0 | `LGPL-2.1-or-later`; additional incorporated-code notices | [libgcrypt@1.10.0](../../licenses/native/libgcrypt@1.10.0), including `LICENSES` |
| libgpg-error 1.42 | `libgpg-error.so.0`, 1.42 | `LGPL-2.1-or-later` | [libgpg-error@1.42](../../licenses/native/libgpg-error@1.42) |
| lz4 1.9.3 | `liblz4.so.1`, 1.9.3 | `BSD-2-Clause` | [lz4@1.9.3](../../licenses/native/lz4@1.9.3) |
| ncurses 6.2 | `libtinfo.so.6`, 6.2.20210508 | `X11-distribute-modifications-variant` | [ncurses@6.2](../../licenses/native/ncurses@6.2); exact distribution patch review remains open |
| util-linux 2.41.6 | `libblkid.so.1`, 2.41.6; `libmount.so.1`, 2.37.4 | `LGPL-2.1-or-later` for these libraries | [util-linux@2.41.6](../../licenses/native/util-linux@2.41.6); [util-linux@2.37.4](../../licenses/native/util-linux@2.37.4) |
| XZ Utils 5.8.4 | `liblzma.so.5`, 5.8.4 | `0BSD` | [xz@5.8.4](../../licenses/native/xz@5.8.4) |

The SPDX identifier `bzip2-1.0.6` names the license text; the shipped library
version is 1.0.8. The retained license itself identifies Bzip2 1.0.8.

D-Bus offers a choice between AFL-2.1 and GPL-2.0-or-later for the library.
Record the selected license and meet its conditions. Do not read the scanner's
comma-separated list as a requirement to apply both licenses. Some D-Bus tools
have different terms.

The GCC evidence identifies a runtime library, not the full compiler suite.
Review the conditions of the Runtime Library Exception for the actual build and
distribution. It is not a blanket waiver of source or other license conditions.
The retained `system_error.cc` shows the upstream copyright and exception notice;
that one file is not the complete corresponding source for `libstdc++`.

The Google finding needs an SBOM correction. The Linux package metadata names
`google-api-core` 2.43.2, declares Apache 2.0, and points to the
`packages/google-api-core` directory in the `google-cloud-python` repository.
The Windows version module also identifies 2.43.2. The separately checked PyPI
2.43.1 wheel has the same package name and Apache-2.0 license. Both versions'
license and metadata files are retained. Confirm which artifact the scanner
used before changing its version record.

LZ4 licenses its library under BSD-2-Clause; other directories generally use
GPLv2. XZ 5.8.4 licenses `liblzma` under 0BSD; its GPL-licensed scripts and build
files do not make that library GPL-3.0-or-later. The util-linux library notices
identify LGPL-2.1-or-later; the project's default GPL license is not the license
for every library. The two observed util-linux library versions need separate
inventory entries.

The retained ncurses license restricts use of copyright holders' names in
advertising or promotion without permission. It does not require an
acknowledgement in every advertisement. Its SPDX identifier is
`X11-distribute-modifications-variant`. The base 6.2 notice is retained; the
6.2.20210508 patches and distribution changes still need review.

## Records and provenance

- [DEPENDENCIES.csv](DEPENDENCIES.csv) maps all ten reported findings to the
  observed files, proposed license corrections, review states, and notice paths.
  The `OSRBBug` fields are empty because no IDs were supplied.
- [LICENSE_SOURCES.json](LICENSE_SOURCES.json) records the source URL, source
  archive or file hash, source member, and retained-file hash for 59 files.
- [ARTIFACT_EVIDENCE.json](ARTIFACT_EVIDENCE.json) identifies the inspected
  archives and matching service payloads. It is not a complete dependency list.

Upstream files are retained without changes. The one declared transformation is
`dbus@1.12.20/SOURCE-NOTICES.txt`: it joins verbatim leading copyright and license
comments from library source files with source-path labels. NVIDIA-authored
records have Apache-2.0 sidecars; those sidecars do not relicense upstream files.

## Open release requirements

- Obtain and record OSRB bug IDs and decisions for the nine findings marked
  **OSRB Bug Required**. The Google finding needs the SBOM correction described
  above. This review does not provide internal approval.
- Match the scanner findings to exact release hashes and file paths. Produce a
  complete SBOM for each service platform, including dependencies outside these
  ten findings. Apply license corrections to that inventory and run the scan
  again.
- Obtain the exact distribution sources, patches, copyright notices, and build
  records for the shipped libraries. Several binaries contain AlmaLinux/RHEL
  package markers; the upstream release alone does not establish the complete
  corresponding source for a distribution-modified library.
- For the selected GPL/LGPL distribution paths, provide the required matching
  source or a valid source offer, as applicable. Confirm source delivery and
  recipient rights, including replacement or relinking of LGPL libraries within
  the PyInstaller executables. Review the GCC exception conditions separately.
- Retain required copyright, attribution, license, and incorporated-code notices,
  including libgcrypt's `LICENSES`. Complete the ncurses patch-level review and
  check util-linux per-file terms against the actual library builds.
- Add the applicable notices, inventory, and source information to service
  release packaging. The CLI release process copies this reference collection,
  but that does not place it in the separate service archives. If service
  archives change, regenerate their checksums and signed manifests through the
  approved release process.

Close each item only after its evidence and review decision are recorded.
