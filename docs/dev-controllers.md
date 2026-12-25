# Build and test development controllers

Dev builds publish signed GitHub Actions artifacts without creating a GitHub Release. Use a CLI built from this checkout so it supports downloading those artifacts.

## Tag and build

The Git tag must be `controllers-dev-<major>.<minor>.<patch>[-<suffix>]`. Suffix segments contain letters or digits and can be separated by `.` or `-`. Throughout the examples, replace `<version>` with the same unused `<major>.<minor>.<patch>[-<suffix>]` value for your new build.

| Purpose | Example |
| --- | --- |
| Git tag that triggers CI | `controllers-dev-<version>` |
| CLI `--service-tag` (either form works) | `controllers-dev-<version>` or `dev-<version>` |
| Installed version reported by the CLI | `dev-<version>` |

To publish a new build, commit your changes and choose an unused tag:

```bash
git tag 'controllers-dev-<version>'
git push origin 'controllers-dev-<version>'
```

This triggers [Build signed development controllers](../.github/workflows/build-controllers-dev.yml). The repository must have `SERVICE_PACKAGE_SIGNING_KEY` configured to match the checked-in public key. CI builds Linux x86_64/ARM64, Windows x86_64, and macOS ARM64, then signs all four packages. macOS requires the configured self-hosted ARM64 runner.

```bash
gh run list --workflow build-controllers-dev.yml --limit 5
gh run watch <run-id> --exit-status
```

Wait for the **entire workflow** to succeed. Find downloads under the run's **Artifacts** section: `signed-controllers-dev-<version>-<platform>`. Each contains the archive and signed companion manifest; retention is **30 days**.

## Install with the CLI

Run from the repository root on your operator machine:

```bash
go build -o noca .
gh auth login
```

Actions artifact downloads require GitHub authentication even for public repositories. The CLI uses `GH_TOKEN`, `GITHUB_TOKEN`, or your `gh` login; the account/token needs repository access and Actions read permission. Authenticate on the operator machine that runs the CLI.

Choose one target:

```bash
# Create a new local VM (requires Multipass; prepares/reuses noca-vm-base).
./noca vm create --service-tag 'dev-<version>'

# Install on an existing Linux machine over SSH; replace host and username.
printf 'SSH password: '
read -rs VM_SSH_PASSWORD
printf '\n'
printf '%s\n' "$VM_SSH_PASSWORD" | ./noca vm add \
  --kind byovm --name linux-dev --host 192.0.2.10 --user ubuntu \
  --os ubuntu-24.04 --password-stdin --service-tag 'dev-<version>'
unset VM_SSH_PASSWORD

# Or install directly on this machine, without SSH.
./noca vm add local --name local-dev --service-tag 'dev-<version>'
```

The CLI selects the target platform, downloads the archive and manifest, verifies signatures/checksums and build provenance, then installs the controllers. Dev tags replace existing controllers. Use `--kind byovm` to deploy services on an existing remote machine; `vm add --kind multipass` only provisions desktop access.

Use a **new tag for every changed build**: verified packages are cached under `~/.noca/cache/services`. Normal release tags such as `v0.0.6` continue to use Releases; dev tags use Actions.

## Verify and test

Use the registered name (`linux-dev` below, or the name printed by `vm create`):

```bash
./noca vm test linux-dev
./noca vm services status linux-dev
```

Expect version `dev-<version>` and computer, browser, and terminal services all live and ready. These commands check connectivity and health; they do not exercise desktop input.

For a Linux desktop smoke test, copy [smoke_live_service.py](../controllers/computer_controller/scripts/smoke_live_service.py) onto the target. Run it from a terminal in the **unlocked target desktop session**, as the service user, with Python GTK bindings and `xdotool` installed:

```bash
python3 smoke_live_service.py --desktop-input \
  --token-file '/opt/noca/services/dev-<version>/service-auth-token' \
  --ca-file '/opt/noca/services/dev-<version>/service-tls/ca.pem'
```

This tests TLS/authentication, screenshots, mouse input, accessibility, typing, replay, and keyboard shortcuts using a disposable window. Keep the desktop unlocked: health can report ready while the lock screen prevents input. For browser/terminal and sandbox testing, see the [controller APIs](controllers.md) and [Lite request workflow](cli-protocol-spec.md).
