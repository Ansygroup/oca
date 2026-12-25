# Changelog

Record notable NOCA changes here. Release entries should correspond to published versions.

## Unreleased

### Added

- GitHub issue and pull-request templates and community policies from the previous repository.
- Apache License 2.0, a project notice, refreshed Go/npm dependency inventories, and upstream third-party license files.
- GitHub Actions CI and release workflow templates.
- A Dev Container and local `act` configuration and instructions.
- A readiness checklist for the current GitHub migration.

### Changed

- **Breaking change** — The default host directory is `~/.noca`. Existing settings, credentials, gateway registrations and VM records are not imported. Configure a fresh host, or set an explicit configuration path and credential root.
- Install the `noca-agent` Python distribution and use `python -m noca_agent`. Native sandboxes use `/app/.noca_runs` for task state and `/sandbox/.noca` for MCP configuration.
- Use the CLI, agent and signed controllers from the same release. Controller manifests use `noca-service-package-manifest+jws`. The default install roots are `/opt/noca/services` on Linux, `~/.noca/services` on macOS and `<TEMP>/noca-services` on Windows.

- Use NOCA in CLI messages and the VM dashboard. New gateway registrations use `noca-<suffix>`, the sandbox package is `noca-ubuntu-24.04`, and the router probe uses `noca/_probe`. Multipass provisions a new `noca-vm-base` on first use and leaves the previous base alone.

- Release controller archives as `noca-controllers-<platform>-v<version>` with a matching signed `.manifest.json` file for each archive. Use a fresh release because the signature covers the archive name.

- Publish native/Lite agent images to `ghcr.io/nvidia/noca` and signatures to `ghcr.io/nvidia/noca/signatures`. Update native CLI defaults and document access for both packages. The separately published pinned Codex image keeps its existing location.

- Require Go 1.26.12 and update `golang.org/x/net` to v0.64.0 (with `golang.org/x/crypto` v0.60.0) to address GO-2026-7049, GO-2026-7051, and GO-2026-7052. Refresh the matching distribution notices and inventories.

- Use NVIDIA-Labs Open Computer Agent (NOCA) as the public project name.
- Rename the CLI commands to `noca` and `noca-agent`, CLI release archives to `noca_<version>_<os>_<arch>.tar.gz`, and the local agent skill to `noca-cli`. Update installers, help, and command examples.
- **Breaking change** — Switch to the `NOCA_*` environment variable prefix in shell profiles, CI, service definitions and deployment scripts. In `config.yaml`, move the services version setting to `noca_services_version`. The old names are no longer read. Deploy the CLI, controller packages and agent image from the same release together. Older controllers expect different TLS and authentication variable names.

- Added SPDX headers to NVIDIA-authored source files while preserving third-party licenses.
- Moved VM service-package discovery and downloads to GitHub Releases, including optional GitHub authentication and prerelease selection.
- Retained mandatory signed-package verification, all service target platforms, cache locking, and the AWS/S3 path.
- Removed obsolete service-package endpoint documentation and the signature verifier's dependency on a specific CI build provider.
- Removed GitLab CI jobs and their CI-only Sonar configuration and historical plans; GitHub Actions provides CI and CLI release packaging.

### Migration status

Public agent-image access, installers, distribution-specific and image dependency reviews, and live release validation are still pending. VM service packages resolve from GitHub and require signed manifests. GitHub Actions provides CI and release packaging; the existing installer URLs and legacy image registries remain separate migration work.
