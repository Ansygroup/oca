#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
if [ "$#" -ne 3 ]; then
  echo "usage: run.sh AGENT_CHECKOUT SERVICES_CHECKOUT EVIDENCE_DIRECTORY" >&2
  exit 2
fi
TASK_CLI_ROOT=$(cd "$(dirname "$0")/../.." && pwd)
TASK_AGENT_ROOT=$(cd "$1" && pwd)
TASK_SERVICES_ROOT=$(cd "$2" && pwd)
mkdir -p "$3"
TASK_EVIDENCE=$(cd "$3" && pwd)
case "$(docker info --format '{{.Architecture}}')" in
  arm64|aarch64) TASK_GOARCH=arm64 ;;
  amd64|x86_64) TASK_GOARCH=amd64 ;;
  *) echo "unsupported Docker architecture" >&2; exit 2 ;;
esac
cd "$TASK_CLI_ROOT"
export GOOS=linux GOARCH="$TASK_GOARCH"
go build -o "$TASK_EVIDENCE/noca" .
go build -o "$TASK_EVIDENCE/service-fixture" ./live_tests/credentials/fixture
for package in vm sandboxcfg managedgateway guardrail; do
  TASK_BINARY=$package
  [ "$package" != managedgateway ] || TASK_BINARY=gateway
  go test -c "./internal/$package" -o "$TASK_EVIDENCE/$TASK_BINARY-linux.test"
done
docker build -t noca-credential-tests:local live_tests/credentials > "$TASK_EVIDENCE/linux-image-build.log" 2>&1
docker run --rm --tmpfs /run --tmpfs /tmp:exec \
  -v "$TASK_CLI_ROOT:/work/cli:ro" -v "$TASK_EVIDENCE:/evidence" \
  noca-credential-tests:local dbus-run-session -- python /work/cli/live_tests/credentials/check.py \
  > "$TASK_EVIDENCE/linux-backend.log" 2>&1
docker run --rm --tmpfs /run --tmpfs /tmp:exec \
  -v "$TASK_CLI_ROOT:/work/cli:ro" -v "$TASK_AGENT_ROOT:/work/agent" \
  -v "$TASK_SERVICES_ROOT:/work/services:ro" -v "$TASK_EVIDENCE:/evidence" \
  noca-credential-tests:local sh -c \
  'pip install --cache-dir /evidence/pip-cache -e /work/agent fastapi uvicorn pytest > /evidence/linux-python-install.log 2>&1 && dbus-run-session -- python /work/cli/live_tests/credentials/integration.py' \
  > "$TASK_EVIDENCE/linux-integration.log" 2>&1
echo "Linux backend, migration, agent, terminal, router, sandbox delivery, and gateway qualification passed."
echo "Run the opt-in systemd and Guardrails host checks separately; see README.md."
