#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Prepare a NOCA VM for the heart-rate board demo: install KiCad 10, put the
# project and the design brief on the Desktop, and open the project in KiCad.
# Run ./fetch-inputs.sh first.
#
#   ./setup.sh <vm-name>

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/vm.sh
. "$here/../common/vm.sh"

demo_require_vm "$@"
vm="$1"

for f in heart_rate_seed_project.zip design_review_notes.txt; do
  if [ ! -f "$here/inputs/$f" ]; then
    echo "missing inputs/$f; run ./fetch-inputs.sh first" >&2
    exit 1
  fi
done

desktop="$VM_HOME/Desktop"
project="$desktop/heart_rate_project"

echo "Checking KiCad 10 (installation can take 10 minutes or more)..."
vm_sudo "$vm" "
  set -e
  export DEBIAN_FRONTEND=noninteractive
  has_kicad_10() {
    command -v kicad >/dev/null 2>&1 && kicad-cli version 2>/dev/null | grep -Eq '^10([.]|$)'
  }
  if ! has_kicad_10; then
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 update -qq
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 install -y --no-install-recommends software-properties-common ca-certificates gnupg unzip
    add-apt-repository -y ppa:kicad/kicad-10.0-releases
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 update -qq
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 install -y kicad
    if ! has_kicad_10; then
      echo 'KiCad 10 is required. Check kicad-cli version before retrying.' >&2
      exit 1
    fi
  fi
  command -v unzip >/dev/null 2>&1 || apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 install -y unzip
"

vm_push "$vm" "$here/inputs/design_review_notes.txt" "$desktop/design_review_notes.txt"
vm_push "$vm" "$here/inputs/heart_rate_seed_project.zip" "/tmp/heart_rate_seed_project.zip"
vm_run "$vm" "
  set -e
  pkill -x kicad || true
  rm -rf '$project' '$desktop/heart_rate_project_completed.zip'
  mkdir -p '$project'
  unzip -q /tmp/heart_rate_seed_project.zip -d '$project'
  rm -f /tmp/heart_rate_seed_project.zip
"
vm_open "$vm" "kicad '$project/heart_rate_power.kicad_pro'"

echo "Ready: KiCad is open on $vm with $project."
