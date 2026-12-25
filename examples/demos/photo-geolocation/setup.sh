#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Prepare a NOCA VM for the photo geolocation demo: put the photo on the
# Desktop and remove any answer left by an earlier run.
#
#   ./setup.sh <vm-name>

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/vm.sh
. "$here/../common/vm.sh"

demo_require_vm "$@"
vm="$1"

vm_push "$vm" "$here/inputs/my_image.png" "$VM_HOME/Desktop/my_image.png"
vm_run "$vm" "rm -f '$VM_HOME/Desktop/position.txt'"

echo "Ready: $VM_HOME/Desktop/my_image.png is on $vm."
