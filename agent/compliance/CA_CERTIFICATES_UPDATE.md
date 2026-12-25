# CA certificates Ubuntu revision review

Reviewed 2026-11-05 after fresh agent image builds installed
`ca-certificates` version `20260816ubuntu0.24.04.2`, while the license registry
expected `20260816ubuntu0.24.04.1`.

The passing PR builds reused cached APT layers. The subsequent `main` builds
installed the new package from Ubuntu repositories. Both runs resolved the
NVIDIA Ubuntu `24.04` tag to the same index digest:
`sha256:d9461f428eea54e553add3a5158a0f245c6e1ea73efc59fff8e98e3d4a38e378`.

## License and source review

The package and exact source were downloaded through authenticated Ubuntu APT
indexes on ARM64 and AMD64. Both architectures receive the same `all` binary
package and source files. The copyright text is byte-identical to the reviewed
`.1` text. The version-specific SPDX LicenseRef now points to the same terms for
`.2`: GPL-2.0-or-later for the specified scripts and packaging files, and MPL-2.0
for the specified Mozilla certificate data. Per-file scope is retained.

The package changelog records synchronous certificate updates with hooks,
forwarding of `--fresh` to hooks, a minimum compatible Java hook version, removal
of a stale temporary bundle, and hook documentation changes. The certificate
update scripts still run as separate processes. No linking or NVIDIA software
connection described in `COPYLEFT_USAGE.md` changes. The source plan requests
the exact `.2` source archive, including the distribution changes.

## Reviewed hashes

| File | SHA-256 |
| --- | --- |
| Installed copyright text | e85e1bcad3a915dc7e6f41412bc5bdeba275cadd817896ea0451f2140a93967c |
| ca-certificates_20260816ubuntu0.24.04.2_all.deb | f9fbacd417b515450b831032cc39d18059e9874e67525679a43c16071dabf9a0 |
| ca-certificates_20260816ubuntu0.24.04.2.dsc | 0164d7c225d68f4fbaa85999105d8f8a9469c4a9a24db6291996f5360351c0f0 |
| ca-certificates_20260816ubuntu0.24.04.2.tar.xz | 1d377f2d37bc8af1b49ec215582d269e3d6602a7318222669d008b40cf971f5b |

Agent CI now refreshes the base tag and rebuilds `build`, `runtime`, and
`source-bundle` for trusted PRs and `main`. Cached APT installs cannot hide
repository changes in these checks. The exact package/version review and source
delivery checks remain required. The floating tag and APT repositories can still
change between runs.
