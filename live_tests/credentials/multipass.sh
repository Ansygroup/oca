#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Use an explicitly selected disposable VM. Python is masked only inside a
# private mount namespace; the VM's interpreters and desktop remain unchanged.
vm=${1:?usage: multipass.sh EXISTING_VM [EVIDENCE_DIRECTORY]}
evidence=${2:-$(mktemp -d)}
mkdir -p "$evidence"
evidence=$(cd "$evidence" && pwd)
root=$(cd "$(dirname "$0")/../.." && pwd)
case "$(multipass exec "$vm" -- uname -m)" in
    aarch64) arch=arm64 ;;
    x86_64) arch=amd64 ;;
    *) echo 'Unsupported VM architecture' >&2; exit 1 ;;
esac
(
    cd "$root"
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$evidence/vm-linux.test" ./internal/vm
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -o "$evidence/service-fixture" ./live_tests/credentials/fixture
)
work=$(multipass exec "$vm" -- mktemp -d /tmp/noca-credential-test.XXXXXXXX)
tester=$(multipass exec "$vm" -- id -un)
trap 'multipass exec "$vm" -- rm -rf -- "$work"' EXIT
multipass transfer "$evidence/vm-linux.test" "$evidence/service-fixture" "$vm:$work/"
multipass exec "$vm" -- sudo -n unshare --mount --propagation private --fork bash -s -- "$work" "$tester" <<'GUEST' | tee "$evidence/multipass-no-python.log"
set -euo pipefail
work=$1
tester=$2
for executable in /usr/bin/python* /usr/local/bin/python*; do
    if [ -f "$executable" ] && [ -x "$executable" ] && [ ! -L "$executable" ]; then
        mount --bind /bin/false "$executable"
    fi
done
if python3 -c 'raise SystemExit(0)' 2>/dev/null; then
    echo 'Python execution was not disabled' >&2
    exit 1
fi
echo 'Python execution is disabled in the test mount namespace.'
runuser -u "$tester" -- env \
    NOCA_CREDENTIAL_RUNTIME_LIVE=1 \
    NOCA_CREDENTIAL_SERVICE_FIXTURE="$work/service-fixture" \
    "$work/vm-linux.test" \
    -test.run '^(TestLiveSecureCredentialDeployment|TestSecureLinuxVerifierFiles|TestSecureRuntimeTokenTransport|TestServiceTokenVerifiers|TestCredentialContractValidation|TestSecureReadinessUsesCanonicalRoutesOverTLS)$' \
    -test.v -test.timeout=4m
GUEST
if grep -q -- '--- SKIP: TestLiveSecureCredentialDeployment' "$evidence/multipass-no-python.log"; then
    echo 'Live deployment was skipped; this is not a successful qualification.' >&2
    exit 1
fi
if ! grep -Eq -- '^--- PASS: TestLiveSecureCredentialDeployment \(' "$evidence/multipass-no-python.log"; then
    echo 'Live deployment did not report PASS; this is not a successful qualification.' >&2
    exit 1
fi
