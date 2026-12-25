#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Build the OpenShell supervisor image locally from an operator-supplied
# source checkout, for use as OCA_OPENSHELL_SUPERVISOR_IMAGE.
#
# OCA ships no supervisor image and never pulls one from NVIDIA. This
# script only runs `docker build` on a build context YOU provide (your
# own OpenShell v0.1.4 source checkout and its supervisor Dockerfile).
# It never pushes, never signs and never contacts a registry: pushing
# the image to a registry you control, and reading back its digest, are
# your explicit steps (printed at the end). See docs/openshell-operator.md.
#
# Usage:
#   build_supervisor_image.sh --context DIR --image NAME [--arch amd64|arm64]
#                             [--dockerfile PATH] [--dry-run]
#
# NAME is the image reference in a registry you control, without a tag
# digest, e.g. ghcr.io/<your-org>/openshell-supervisor:v0.1.4
# References under ghcr.io/nvidia/ are refused.

set -eu

context=""
dockerfile=""
image=""
arch=""
dry_run=0

usage() {
	echo "usage: $0 --context DIR --image NAME [--arch amd64|arm64] [--dockerfile PATH] [--dry-run]" >&2
	exit 2
}

while [ $# -gt 0 ]; do
	case "$1" in
	--context) [ $# -ge 2 ] || usage; context="$2"; shift 2 ;;
	--dockerfile) [ $# -ge 2 ] || usage; dockerfile="$2"; shift 2 ;;
	--image) [ $# -ge 2 ] || usage; image="$2"; shift 2 ;;
	--arch) [ $# -ge 2 ] || usage; arch="$2"; shift 2 ;;
	--dry-run) dry_run=1; shift ;;
	*) usage ;;
	esac
done

[ -n "$context" ] || usage
[ -n "$image" ] || usage

case "$(printf '%s' "$image" | tr '[:upper:]' '[:lower:]')" in
ghcr.io/nvidia/*)
	echo "error: refusing to build for NVIDIA's registry: $image" >&2
	echo "Use a registry you control, e.g. ghcr.io/<your-org>/openshell-supervisor:v0.1.4" >&2
	exit 1
	;;
*@sha256:*)
	echo "error: --image must be a name (optionally tagged), not a digest reference: $image" >&2
	exit 1
	;;
esac

if [ ! -d "$context" ]; then
	echo "error: build context is not a directory: $context" >&2
	echo "Point --context at your own OpenShell v0.1.4 source checkout." >&2
	exit 1
fi
if [ -n "$dockerfile" ] && [ ! -f "$dockerfile" ]; then
	echo "error: Dockerfile not found: $dockerfile" >&2
	exit 1
fi
if [ -z "$dockerfile" ] && [ ! -f "$context/Dockerfile" ]; then
	echo "error: no Dockerfile in $context; pass --dockerfile PATH to the" >&2
	echo "supervisor Dockerfile from your OpenShell source checkout." >&2
	exit 1
fi

if [ -z "$arch" ]; then
	case "$(uname -m)" in
	x86_64 | amd64) arch="amd64" ;;
	aarch64 | arm64) arch="arm64" ;;
	*)
		echo "error: unsupported host architecture: $(uname -m); pass --arch" >&2
		exit 1
		;;
	esac
fi
case "$arch" in
amd64 | arm64) ;;
*)
	echo "error: --arch must be amd64 or arm64, got: $arch" >&2
	exit 1
	;;
esac

set -- docker build --platform "linux/$arch" --tag "$image" \
	--label "org.opencontainers.image.version=v0.1.4" \
	--label "org.opencontainers.image.title=openshell-supervisor (operator-built for OCA)"
if [ -n "$dockerfile" ]; then
	set -- "$@" --file "$dockerfile"
fi
set -- "$@" "$context"

if [ "$dry_run" -eq 1 ]; then
	echo "dry-run, would execute:"
	printf ' %s' "$@"
	echo
	exit 0
fi

if ! command -v docker >/dev/null 2>&1; then
	echo "error: docker is not installed or not on PATH." >&2
	echo "Install Docker yourself, or re-run with --dry-run to see the command." >&2
	exit 1
fi

echo "building $image for linux/$arch from $context (local only, no push)"
"$@"

image_id="$(docker image inspect --format '{{.Id}}' "$image")"
echo "built: $image"
echo "local image ID: $image_id"
cat <<EOF

Next steps are yours; this script does not push or sign anything:
  1. Push to a registry you control:   docker push $image
  2. Read back the registry digest:    docker buildx imagetools inspect $image
  3. Pin it for OCA (digest, not tag):
       export OCA_OPENSHELL_SUPERVISOR_IMAGE=<name>@sha256:<digest from step 2>
  4. Verify everything offline:
       python3 scripts/openshell/verify_operator_openshell.py
EOF
