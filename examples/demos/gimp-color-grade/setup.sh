#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Prepare a NOCA VM for the colour grading demo: install GIMP and Darktable,
# put the three photos in ~/Pictures and open the photo to edit in GIMP.
# Run ./fetch-inputs.sh first.
#
#   ./setup.sh <vm-name>

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/vm.sh
. "$here/../common/vm.sh"

demo_require_vm "$@"
vm="$1"

if [ ! -f "$here/inputs/task_photos.zip" ]; then
  echo "missing inputs/task_photos.zip; run ./fetch-inputs.sh first" >&2
  exit 1
fi

pictures="$VM_HOME/Pictures"

echo "Installing GIMP and Darktable (a few minutes the first time)..."
vm_sudo "$vm" "
  set -e
  export DEBIAN_FRONTEND=noninteractive
  if ! command -v gimp >/dev/null 2>&1 || ! command -v darktable >/dev/null 2>&1 || ! command -v unzip >/dev/null 2>&1; then
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 update -qq
    apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=3 install -y gimp darktable unzip
  fi
"

vm_push "$vm" "$here/inputs/task_photos.zip" "/tmp/task_photos.zip"
vm_run "$vm" "
  set -e
  pkill -x gimp || true
  mkdir -p '$pictures'
  unzip -qjo /tmp/task_photos.zip 'task_photos/IMG_*.jpg' -d '$pictures'
  rm -f /tmp/task_photos.zip '$pictures/IMG_7318_edited.jpg'
"
vm_open "$vm" "gimp '$pictures/IMG_7318_original.jpg'"

echo "Ready: GIMP is open on $vm with $pictures/IMG_7318_original.jpg."
