#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Prepare a NOCA VM for the train booking demo: run the mock Trippza booking
# site inside the VM on http://localhost:3000, put the travellers' details and
# the rail map on the Desktop.
# Run ./fetch-inputs.sh first. Running this again resets the site: all bookings
# are forgotten and ticket availability starts over.
#
#   ./setup.sh <vm-name>

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/vm.sh
. "$here/../common/vm.sh"

demo_require_vm "$@"
vm="$1"

for f in trippza_site.zip initial_state.json desktop_file.zip; do
  if [ ! -f "$here/inputs/$f" ]; then
    echo "missing inputs/$f; run ./fetch-inputs.sh first" >&2
    exit 1
  fi
done

vm_sudo "$vm" "
  set -e
  export DEBIAN_FRONTEND=noninteractive
  if ! command -v node >/dev/null 2>&1 || ! command -v unzip >/dev/null 2>&1 ||
     ! command -v curl >/dev/null 2>&1 || ! command -v ss >/dev/null 2>&1; then
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 update -qq
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 install -y --no-install-recommends nodejs unzip curl iproute2
  fi
"

vm_start_site "$vm" "$here" \
  "$here/inputs/trippza_site.zip" "$here/inputs/initial_state.json" "$here/inputs/desktop_file.zip"
echo "Ready: the Trippza site is running on $vm at http://localhost:3000."
