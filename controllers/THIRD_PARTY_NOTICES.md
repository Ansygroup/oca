# Services third-party notices

NVIDIA-authored service code uses Apache-2.0. Dependencies, native libraries,
Python, PyInstaller, browsers, and operating-system frameworks retain their own
terms. The service build does not relicense those components.

`requirements.txt` and the component requirement files declare source
dependencies. `requirements-test.lock` pins the cross-platform
runtime/test environment for CI; it is not a complete binary SBOM or a native
release lock. Patched native inputs and hashes remain in
`security/native-sources.json` and the Windows runtime build scripts.

The existing [services v0.1.0 review](../third_party/inventories/controllers/FULL_RELEASE_REVIEW.md)
is at repository root, outside this directory. It describes those inspected
release archives, not newly built executables. Its unresolved license, source,
relinking, and approval items remain open. Each new release needs an inventory
of its actual binaries, matching notices and sources, and its own release review.

Package staging collects available license, copyright, and attribution files
from the build environment into `third_party/`, with a package/version summary.
That collection is labelled as build-environment evidence. It can include build
and test packages which are absent from an executable. It does not establish a
complete native-library inventory or close missing upstream notice records.
Generated package metadata must be reviewed before publication. Preserve any
required LGPL replacement/relinking rights and corresponding source delivery.

Python source and native build recipes are in
https://github.com/NVIDIA/NOCA/tree/main/controllers . Runtime Chromium is
provisioned separately by the host launchers; it is not embedded in the service
executables. Its external distribution retains its own terms.
