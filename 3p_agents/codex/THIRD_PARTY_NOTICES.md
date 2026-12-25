# Codex harness third-party notices

The NVIDIA-authored harness uses Apache-2.0; see [LICENSE](LICENSE) and
[NOTICE](NOTICE). Third-party components retain their own terms.

## OpenAI Codex CLI

The Dockerfile installs the unmodified npm package `@openai/codex` at **0.162.1**
and its architecture-specific Linux binary. Codex CLI is Copyright 2025 OpenAI,
licensed under **Apache-2.0**. Its upstream license and notice are retained
verbatim:

- [Codex CLI LICENSE](third_party/licenses/codex-cli@0.162.1/LICENSE)
- [Codex CLI NOTICE](third_party/licenses/codex-cli@0.162.1/NOTICE)
- [Ratatui MIT license](third_party/licenses/ratatui@0.30.2/LICENSE), for the code
  identified in Codex's NOTICE. The pinned Codex source declares Ratatui 0.30.2.

[LICENSE_SOURCES.json](third_party/LICENSE_SOURCES.json) records the upstream
release tags, immutable source commits, source URLs, and SHA-256 hashes. These
files are included in the harness wheel's `.dist-info/licenses` directory and
under `/app/third_party` in the image. `scripts/verify-image.sh` checks their
hashes, installed wheel copies, and the installed Codex version. Update the
notices and provenance when changing `CODEX_VERSION`.

The Codex executable is downloaded during the local image build; its source and
binary are not vendored in this directory. Codex's additional installed resource
notices, including its voice resource `NOTICE.md`, are preserved in the npm
package. The retained top-level license and attribution supplement those files;
they are not a complete inventory of every component compiled into Codex.

## Other runtime dependencies

The three direct requirements already have matching license texts in NOCA's
shared collection. The current image resolves them as follows:

| Requirement | Installed version | License | Retained upstream text |
| --- | --- | --- | --- |
| `httpx>=0.27.0` | 0.28.1 | BSD-3-Clause | [HTTPX LICENSE.md](../../third_party/licenses/python/httpx@0.28.1/licenses/LICENSE.md) |
| `pydantic>=2.7.0` | 2.14.2 | MIT | [Pydantic LICENSE](../../third_party/licenses/python/pydantic@2.14.2/licenses/LICENSE) |
| `psutil==7.2.2` | 7.2.2 | BSD-3-Clause | [psutil LICENSE](../../third_party/licenses/python/psutil@7.2.2/psutil-7.2.2.tar.gz/psutil-7.2.2/LICENSE) |

[DEPENDENCY_LICENSES.json](third_party/DEPENDENCY_LICENSES.json) records the
immutable upstream repository URLs and hashes verified against those retained
texts. Their installed Python distributions already include the same licenses;
no duplicate source copies are needed here. The image verification checks the
installed versions and license hashes. The lower bounds for HTTPX and Pydantic
are not version pins: update this record if a changed base or dependency upgrade
resolves different versions.

The pinned NOCA base supplies `noca-agent` and its dependencies and notices.
The harness adds psutil, installs Codex via npm, and uses Ubuntu's Node.js, npm,
Git and certificate packages. Preserve the installed Python `.dist-info`
license files, npm package notices and `/usr/share/doc` copyright files. See
[agent notices](../../agent/THIRD_PARTY_NOTICES.md) and the
[repository notices](../../THIRD_PARTY_NOTICES.md) for their scope. The existing
native-agent image inventory does not describe these Codex image additions.
