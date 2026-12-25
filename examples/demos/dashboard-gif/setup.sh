#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Prepare a NOCA VM for the dashboard GIF demo: serve the sample dashboard
# inside the VM at http://localhost:4000.
# Run ./fetch-inputs.sh first.
#
#   ./setup.sh <vm-name>

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/vm.sh
. "$here/../common/vm.sh"

demo_require_vm "$@"
vm="$1"

if [ ! -f "$here/inputs/website.zip" ]; then
  echo "missing inputs/website.zip; run ./fetch-inputs.sh first" >&2
  exit 1
fi

vm_sudo "$vm" "
  set -e
  export DEBIAN_FRONTEND=noninteractive
  if ! command -v unzip >/dev/null 2>&1 ||
     ! command -v curl >/dev/null 2>&1 || ! command -v ss >/dev/null 2>&1; then
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 update -qq
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 install -y unzip curl iproute2
  fi
"

vm_start_site "$vm" "$here" "$here/inputs/website.zip"
echo "Ready: the dashboard is running on $vm at http://localhost:4000."
