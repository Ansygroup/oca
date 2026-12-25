# Agent third-party notices

NVIDIA-authored agent code uses Apache-2.0. See LICENSE and NOTICE. Dependencies
retain their own license terms, copyrights, notices, and incorporated-code terms.

The runtime and development dependency versions are recorded in `uv.lock`.
Installed dependency wheels normally retain their own license and notice files
under their package or `.dist-info/licenses` directories. Preserve those files
when redistributing an environment or image.

Two runtime packages omit license text files in their published wheels and source
distributions. Their exact upstream release license files are supplied here:

| Package | Version | License | Retained license and attribution |
| --- | --- | --- | --- |
| fastmcp-slim | 4.1.6 | Apache-2.0 | `third_party/licenses/fastmcp-slim@4.1.6/LICENSE` |
| logfire-api | 5.4.0 | MIT | `third_party/licenses/logfire-api@5.4.0/LICENSE` |

`third_party/LICENSE_SOURCES.json` records their release tags, immutable upstream
commits, source URLs, and SHA-256 hashes. These texts are copied without changes.
The Logfire license retains Pydantic Services' copyright and permission notice.
The application wheel includes these supplemental files under its own
`.dist-info/licenses` directory. The container installs that wheel unchanged.

This is a supplement for missing notices, not a replacement for the license files
already installed with dependencies. Image distributions also need Python's
license and incorporated-software terms, Ubuntu package copyright files, and
notices for bundled native libraries and tools. Those installed files must be
retained and checked against each released image.

The repository's [shared license collection](../third_party/licenses/README.md)
holds package notices for the CLI, controllers, agent image, and documentation.
The [agent image inventory](../third_party/inventories/agent-image/README.md)
records added and updated packages above the exact Ubuntu 24.04 base in the
inspected agent builds.
Unchanged approved-base packages are excluded from our added-software
source-delivery scope. Source references and notices do not establish completed
source delivery: matching sources and patches for added dependencies and
incorporated code must also be available to image recipients. The Go and npm
inventories describe their own components.
