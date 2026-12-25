# Signed service-package manifests

Service archives require an Ed25519-signed `.manifest.json` sidecar before the
Go CLI will deploy them. The signing helper is at
`scripts/service_package_manifest.py`. Manual builds produce unsigned review
archives. For GitHub Releases, the publishing job signs the archives after all
four native builds pass. Native build jobs receive no signing key.

## Format and trust

The schema is version 1. The envelope contains base64url `payload` and
`protected` fields plus an Ed25519 `signature`. The signature covers the ASCII
string `<protected>.<payload>`. The protected header contains `alg=EdDSA`, the
manifest type, and the SHA-256 identifier of the trusted public key's DER encoding.

The signed payload binds archive name, SHA-256, byte size, service version,
platform, architecture, media type, source commit/ref, project, workflow run,
and job identity. Manifests default to build system `github-actions`.
`--build-system` allows an explicit other producer.
Never obtain the trust anchor only from the same location as the archive. The
CLI pins its trusted public key separately. A key change requires a controlled
rotation and consumer update before new packages are distributed.

## Local signing and verification

Keep the production private key outside the checkout. On a trusted release
builder, provide the real artifact and build identity:

```sh
python scripts/service_package_manifest.py create \
  --artifact noca-controllers-linux-x86_64-v1.2.3.tar.gz \
  --output noca-controllers-linux-x86_64-v1.2.3.tar.gz.manifest.json \
  --private-key /secure/path/service-package-private.pem \
  --version 1.2.3 --platform linux --architecture x86_64 \
  --media-type application/gzip --build-system github-actions \
  --project-id "$GITHUB_REPOSITORY_ID" --project-path "$GITHUB_REPOSITORY" \
  --source-commit "$GITHUB_SHA" --source-ref "$GITHUB_REF_NAME" \
  --pipeline-id "$GITHUB_RUN_ID" \
  --pipeline-url "$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID" \
  --job-id "$GITHUB_JOB" \
  --job-url "$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"

python scripts/service_package_manifest.py verify \
  --artifact noca-controllers-linux-x86_64-v1.2.3.tar.gz \
  --manifest noca-controllers-linux-x86_64-v1.2.3.tar.gz.manifest.json \
  --public-key /trusted/path/service-package-public.pem
```

Verification fails for an untrusted key, invalid signature, changed archive
name, size or SHA-256. Every manifest field is required. No private key is
included in this repository. The Go CLI accepts source refs `v<version>`
and `services-v<version>` for the matching artifact version.

## Publication requirements

Use CLI `v<version>` or controller-only `services-v<version>` GitHub Release tags
and use these package names:
`noca-controllers-linux-{x86_64,arm64}-v<version>.tar.gz`,
`noca-controllers-windows-v<version>.zip`, and
`noca-controllers-macos-arm64-v<version>.tar.gz`.
Each archive has its own `<archive>.manifest.json` sidecar. Complete native
qualification, notice/source/relinking review, and release approval before signing.

Configure the repository Actions secret `SERVICE_PACKAGE_SIGNING_KEY` with the
existing Ed25519 private PEM key that matches
`security/service-package-signing-public.pub`. Preserve real newlines. The
publishing job writes the key to a temporary owner-only file, signs each archive,
verifies every manifest with the checked-in public key, and removes the key.
A missing or mismatched key stops publication. It uploads archive/manifest pairs
and `controller-checksums.txt` together. See the
[release setup](development.md#archives-and-publication).

The Go CLI validates the signature and archive
identity before caching and again before deployment. GitHub Actions build
artifacts alone are not deployable release packages.
