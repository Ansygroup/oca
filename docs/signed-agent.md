# Signed default agent

## Image and trust key

The default base image is:

```text
ghcr.io/ansygroup/oca:latest
```

The CLI embeds [security/cosign.pub](../security/cosign.pub). No private key is included.
The CLI does not load a verification key from the current directory or registry.
Changing the trust key requires a reviewed CLI update.

By default, before the CLI builds an image and asks OpenShell to start a new native-agent sandbox, the CLI:

1. Applies the existing image pull policy and prepares registry credentials when needed.
2. Reads the selected image's repository manifest digest from Docker. A Docker image ID is not a manifest digest.
3. Runs Cosign with the embedded public key against `repository@sha256:...`.
4. Checks the verified claims for the same digest and expected repository identity.
5. Builds the sandbox with that exact immutable `FROM` reference and records it in `sandboxes.yaml`.

A missing signature, unavailable verifier, bad signature, bad claims, or missing
repository digest stops creation before OpenShell creates the sandbox. The check
runs even with a cached image or `--pull-policy never`, unless
`--skip-image-verification` is explicitly set for that creation.
Registry credentials use the existing temporary `DOCKER_CONFIG`; verification
does not put a token in command arguments or progress output. The temporary
configuration is removed on success and failure.

The default signature repository is `<image-repository>/signatures`, as in the
agent signing job.

The GitHub CLI release workflow builds native AMD64 and ARM64 images, signs
both platform manifests and the multi-platform index with this same key, and stores its
signatures in the GHCR `signatures` repository. `NOCA_AGENT_SIGNATURE_REPOSITORY` can select another private
signature repository. It does not change the trusted key or disable verification.

## Local development images

Use `--skip-image-verification` to create a native or Lite sandbox from an
unsigned development image. The flag applies only to that creation. Verification
remains enabled by default for later commands.

Build or load the image into the same Docker daemon used by the managed gateway,
then select its local tag:

```sh
noca sandbox create \
  --agent-image noca-agent:dev \
  --pull-policy never \
  --skip-image-verification
```

This skips Cosign, signature claims, and the requirement for a registry manifest
digest. The build uses the selected image reference, so a locally built image
with no `RepoDigests` is supported. `--pull-policy never` requires a local image
and prevents a registry pull from replacing it. Other pull policies keep their
normal behavior.

Creation prints that verification was skipped and records
`image_verification_skipped: true` in `sandboxes.yaml` and sandbox JSON output.
The image publisher is not authenticated in this mode. Package compatibility,
OpenShell ownership checks, and protected MCP runtime checks still apply.
This option does not skip signed VM service-package verification.

## Cosign setup

Install Cosign in `/usr/bin`, `/usr/local/bin`, or `/opt/homebrew/bin`. These are
fixed lookup locations; the CLI does not search `PATH` for the verifier.
For a different installation, set its absolute path:

```bash
export NOCA_COSIGN_BIN="$HOME/go/bin/cosign"
noca sandbox create
```

The current private signing format is tested with Cosign **v3.1.3**. The CLI uses
`--new-bundle-format=false` and `--insecure-ignore-tlog`, matching that signing job.
The former is deprecated. The latter verifies the signature and digest claims
but **does not verify a transparency log or provide its audit guarantee**. The
private publishing policy must accept that limitation. Future bundle-format
changes must update the publisher and verifier together.

The `latest` tag must refer to an image signed with this key. Publishing a signed
`dev-*` tag does not itself promote `latest`; that remains a release-job action.

With verification enabled, cached images still need access to their signature repository. If the cache path
does not create a temporary login, Cosign uses the operator's existing Docker
registry credentials. Use `--pull-policy always` to obtain the temporary login
from `NOCA_REGISTRY_USERNAME`/`NOCA_REGISTRY_TOKEN` when they are set. `never` is not a fully offline verification mode.

## AWS

With the default image, `AWS_ENV=1` skips registry login and image pulling. An explicit `--agent-image` retains the normal registry and pull-policy flow. The local
alias must refer to a signed agent image pulled from ECR. Mirror both the image
and its Cosign signature artifact without changing the signed manifest digest.
The ECR signature repository must exist, and the instance must have registry
credentials for it. A local Docker load with no ECR `RepoDigest` is insufficient.

For example, after the signed image and signatures have been mirrored:

```bash
AWS_AGENT_REPO=<account-id>.dkr.ecr.<region>.amazonaws.com/noca/agent
aws ecr get-login-password --region <region> |
  docker login --username AWS --password-stdin \
    <account-id>.dkr.ecr.<region>.amazonaws.com
docker pull "$AWS_AGENT_REPO:latest"
docker tag "$AWS_AGENT_REPO:latest" noca-agent:latest
AWS_ENV=1 noca sandbox create
```

Cosign reads signatures from `$AWS_AGENT_REPO/signatures` by default. If the
mirror uses another ECR repository, set `NOCA_AGENT_SIGNATURE_REPOSITORY` to
that repository. Mirrored signatures can retain the original GHCR repository
identity, but their digest must match the selected ECR digest. There is no
fallback to GHCR or to an unsigned local image.

## Scope and compatibility

The native agent is packaged from `agent/`. Default
sandboxes record `agent_runtime: native` and use scoped `openshell sandbox exec`
to run `python3 -m noca_agent`. See [Sandbox Modes](cli/README.md#sandbox-modes)
for task and configuration behavior.

By default, verification also applies to custom native images selected with
`--agent-image` and to version tags selected with `--base-tag`. They must be
signed with the embedded key unless `--skip-image-verification` is explicitly
set. The pinned package retains `AgentRuntime: native`, so the
native configuration and CLI compatibility checks still run. The image must
support the native `list` command and pass the packaged config check.

Lite sandboxes use the native image and are verified the same way.
Codex images are outside this agent-key check. This is an explicit NOCA
verification policy, not a Docker or OpenShell requirement: `verifyAgentBaseImage`
returns before calling Cosign whenever the selected runtime is not `native`.
`--codex` selects `codex`; `--lite` selects `native`. Codex accepts only the locally built `noca-codex:local` image. See the [Codex documentation](../hosted_docs/docs/docs/managed.mdx#codex)
for the supported image and runtime configuration. Image verification occurs during sandbox creation.

The native/Lite verification is equivalent to this command, with the public key
extracted from the CLI's embedded asset and the image resolved to its manifest digest:

```text
COSIGN_REPOSITORY=<image-repository>/signatures
cosign verify --key <embedded-public-key-file> \
  --new-bundle-format=false --insecure-ignore-tlog \
  <image-repository>@sha256:<selected-manifest-digest>
```

After Cosign succeeds, NOCA also checks its returned claims: signature type,
manifest digest, and repository identity must match the selected image or its
approved upstream identity. The build then uses that exact verified digest.

## Validation

Run the Go tests and lint checks for the CLI. The opt-in Docker smoke test
verifies the signature, builds the pinned derived image, checks its non-root
user and native config, and exercises list/status/pause/stop/result/events.
It does not call a model or deploy an OpenShell gateway. Its temporary image
and container are removed after the test.

The smoke test needs a current signed image compatible with main, Docker,
private registry access, and Cosign:

```bash
NOCA_RUN_SIGNED_AGENT_SMOKE=1 \
NOCA_COSIGN_BIN="$HOME/go/bin/cosign" \
  go test ./internal/sandboxpkg \
    -run '^TestLiveSignedAgentSandboxBuildAndNativeProtocol$' -v -count=1
```
