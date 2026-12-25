# SQLite Ubuntu revision review

Reviewed 2026-11-05 for the agent image build failure caused by Ubuntu installing
`libsqlite3-0` revision `3.45.1-1ubuntu2.9` while the registry expected `2.8`.

The NVIDIA Ubuntu `24.04` tag still resolves to index digest
`sha256:d9461f428eea54e553add3a5158a0f245c6e1ea73efc59fff8e98e3d4a38e378`.
The new SQLite revision comes from the Ubuntu APT repositories. The Dockerfile
continues to use the tag, as requested. APT can update even when the base image
tag resolves to the same digest.

## License and usage review

The exact ARM64 and AMD64 `2.9` packages were downloaded using authenticated
Ubuntu package indexes. Their installed copyright files are byte-identical to
the reviewed `2.8` text, SHA-256:
`78e9df8f8153c91c762ec970b82d224ac4d30f05aa7773e7e17e268141e53873`.

The new version-specific SPDX LicenseRef points to that unchanged text. SQLite's
runtime retains its public-domain dedication; GPL terms for the specified
packaging files remain scoped to those files. The Python SQLite dynamic-library
usage and proprietary-software relationship described in `COPYLEFT_USAGE.md`
are unchanged by this package revision.

The package changelog records a fix for a query-preparation segmentation fault
with nested parenthesized joins (LP #2087772), backported from SQLite 3.45.3.
The upstream source archives are unchanged; the Debian patch archive and `.dsc`
are updated. The source plan now requests the exact `2.9` source package.

## Reviewed file hashes

| File | SHA-256 |
| --- | --- |
| libsqlite3-0_3.45.1-1ubuntu2.9_arm64.deb | 01aec95ea34b87819bd0f6befec869d85c7d2979ef031bcdc19ac72cdc87ca7e |
| libsqlite3-0_3.45.1-1ubuntu2.9_amd64.deb | e04c9d3cf7d0fc4d63332bea2395280550a0b5daef35d19c3c079fc2e96a92e5 |
| sqlite3_3.45.1-1ubuntu2.9.debian.tar.xz | 0d5c2b03160a06abba18bc6e41117ee76141aeca3542b6ffbd8dfd2b19dadf4b |
| sqlite3_3.45.1-1ubuntu2.9.dsc | 26aa983a2fcf981df7ff7e1042b78b7e09f7dbc66a40bccd5eed2a112828a35d |
| sqlite3_3.45.1.orig.tar.xz | e32e817f7b4166a301f60b14a711871bfab7d35c1d7e29b585dfc479ae150aa4 |
| sqlite3_3.45.1.orig-www.tar.xz | 79b60798195a024d447e661e5bbc1eb40af50387ebf840e6f581190cc02064b6 |

Both architectures use the same source files. The build still requires the
reviewed package/version set, source archives and patches, and defined licenses.
Future APT version changes continue to require review; no check is bypassed.
