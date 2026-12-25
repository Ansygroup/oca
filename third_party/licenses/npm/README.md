# Documentation dependency notices

This collection covers the 11 non-root entries in [`hosted_docs/package-lock.json`](../../../hosted_docs/package-lock.json), including all optional platform packages. [`THIRD_PARTY_NPM_DEPENDENCIES.csv`](../../../THIRD_PARTY_NPM_DEPENDENCIES.csv) records their package paths, versions, and license declarations.

The published `fern-api` 5.168.0 manifest declares one optional dependency, `@boundaryml/baml` (`^0.219.0`, resolved to 0.219.0). BAML declares Scarf (`^1.3.0`, resolved to 1.4.0) and eight optional native platform packages at 0.219.0. These account for all 11 entries, including Fern itself. Dependency development tools listed in BAML’s own manifest are not installed as transitive dependencies of Fern.

Fern’s published `cli.cjs` loads BAML for AI features, including SDK-diff analysis and automatic versioning; its missing-dependency error names those features explicitly. The CLI also embeds other dependencies: its retained bundled notices identify 62 component names, including Express, Puppeteer, Undici, and js-yaml. That notice-derived count is not a complete dependency inventory, and component versions are not inferred from it.

Upstream license texts are retained without changes in package-and-version directories. Fern’s bundled notices are copied verbatim from the trailing license-information block in its published `cli.cjs`. The source archives below were verified against the integrity values in the lockfile; no package scripts were executed.

| Package | Version | License evidence | Published archive |
| --- | --- | --- | --- |
| `@boundaryml/baml` | 0.219.0 | Metadata declares MIT; shipped [LICENSE](@boundaryml/baml@0.219.0/LICENSE) is Apache-2.0. CSV records `NOASSERTION`. | [npm archive](https://registry.npmjs.org/@boundaryml/baml/-/baml-0.219.0.tgz) |
| `@boundaryml/baml-darwin-arm64` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-darwin-arm64/-/baml-darwin-arm64-0.219.0.tgz) |
| `@boundaryml/baml-darwin-x64` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-darwin-x64/-/baml-darwin-x64-0.219.0.tgz) |
| `@boundaryml/baml-linux-arm64-gnu` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-linux-arm64-gnu/-/baml-linux-arm64-gnu-0.219.0.tgz) |
| `@boundaryml/baml-linux-arm64-musl` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-linux-arm64-musl/-/baml-linux-arm64-musl-0.219.0.tgz) |
| `@boundaryml/baml-linux-x64-gnu` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-linux-x64-gnu/-/baml-linux-x64-gnu-0.219.0.tgz) |
| `@boundaryml/baml-linux-x64-musl` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-linux-x64-musl/-/baml-linux-x64-musl-0.219.0.tgz) |
| `@boundaryml/baml-win32-arm64-msvc` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-win32-arm64-msvc/-/baml-win32-arm64-msvc-0.219.0.tgz) |
| `@boundaryml/baml-win32-x64-msvc` | 0.219.0 | MIT declaration in package metadata and lockfile; no standalone license shipped. | [npm archive](https://registry.npmjs.org/@boundaryml/baml-win32-x64-msvc/-/baml-win32-x64-msvc-0.219.0.tgz) |
| `@scarf/scarf` | 1.4.0 | [Apache-2.0 LICENSE](@scarf/scarf@1.4.0/LICENSE), consistent with package metadata. | [npm archive](https://registry.npmjs.org/@scarf/scarf/-/scarf-1.4.0.tgz) |
| `fern-api` | 5.168.0 | [Apache-2.0 LICENSE](fern-api@5.168.0/LICENSE); [bundled notices](fern-api@5.168.0/BUNDLED_NOTICES.txt). Package metadata omits a license. | [npm archive](https://registry.npmjs.org/fern-api/-/fern-api-5.168.0.tgz) |

BAML’s [0.219.0 source README](https://github.com/BoundaryML/baml/blob/0.219.0/README.md) describes the project as Apache 2. Its [root LICENSE](https://github.com/BoundaryML/baml/blob/0.219.0/LICENSE) is byte-identical to the Apache-2.0 license shipped in the npm wrapper. However, the same version’s [TypeScript package manifest](https://github.com/BoundaryML/baml/blob/0.219.0/engine/language_client_typescript/package.json) declares MIT, as do all nine published BAML package manifests. This is an upstream inconsistency, not evidence of an `MIT OR Apache-2.0` license grant. The wrapper’s CSV entry remains `NOASSERTION` pending clarification; the native entries record their MIT metadata declarations. The native-package MIT declarations do not establish license coverage for all code incorporated into the binaries; no license text has been substituted for the missing upstream files.

This is a lockfile package inventory, not a complete inventory of code embedded inside Fern or BAML. Fern’s separately downloaded preview runtime is outside this inventory. See [THIRD_PARTY_NOTICES.md](../../../THIRD_PARTY_NOTICES.md#documentation-and-separately-installed-components) for distribution scope.
