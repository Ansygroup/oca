#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

base_url="${NOCA_AGENT_SKILL_BASE_URL:-https://example.invalid/oca-private}"
version="${NOCA_AGENT_SKILL_VERSION:-latest}"
skill_name="${NOCA_AGENT_SKILL_NAME:-noca-cli}"
agent="${NOCA_AGENT_SKILL_AGENT:-all}"
mode="install"

case "$skill_name" in
	""|.|..|*..*|/*|*/*)
		echo "Invalid skill name: $skill_name" >&2
		exit 1
		;;
	*)
		# All other values are valid single-component skill names.
		;;
esac

usage() {
	echo "Usage: install-agent-skill.sh [--agent all|codex|claude|agents] [--uninstall]"
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--agent)
			shift
			if [ "$#" -eq 0 ]; then
				usage >&2
				exit 1
			fi
			agent="$1"
			;;
		--uninstall)
			mode="uninstall"
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			usage >&2
			exit 1
			;;
	esac
	shift
done

targets() {
	case "$agent" in
		all)
			printf '%s\n' "$HOME/.codex/skills/$skill_name"
			printf '%s\n' "$HOME/.claude/skills/$skill_name"
			printf '%s\n' "$HOME/.agents/skills/$skill_name"
			;;
		codex)
			printf '%s\n' "$HOME/.codex/skills/$skill_name"
			;;
		claude)
			printf '%s\n' "$HOME/.claude/skills/$skill_name"
			;;
		agents)
			printf '%s\n' "$HOME/.agents/skills/$skill_name"
			;;
		*)
			echo "Unknown agent: $agent. Expected all, codex, claude, or agents." >&2
			exit 1
			;;
	esac
}

if ! target_list="$(targets)"; then
	exit 1
fi

if [ "$mode" = "uninstall" ]; then
	while IFS= read -r target; do
		rm -rf "$target"
		echo "Uninstalled Skill at $target"
	done <<EOF
$target_list
EOF
	exit 0
fi

if [ "$version" = "latest" ]; then
	release_url="${base_url%/}/releases/latest/download"
else
	tag="v${version#v}"
	if ! printf '%s\n' "$tag" | LC_ALL=C grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-dev-v[0-9]+)?$'; then
		echo "Invalid CLI release version: $version" >&2
		exit 1
	fi
	release_url="${base_url%/}/releases/download/${tag}"
fi

tmp_dir="$(mktemp -d)"
cleanup() {
	rm -rf "$tmp_dir"
}
trap cleanup EXIT INT TERM

download() {
	url="$1"
	output="$2"
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL "$url" -o "$output"
	elif command -v wget >/dev/null 2>&1; then
		wget -q "$url" -O "$output"
	else
		echo "Neither curl nor wget is available." >&2
		exit 1
	fi
}

archive="$tmp_dir/$skill_name.tar.gz"
download "${release_url}/$skill_name.tar.gz" "$archive"
download "${release_url}/checksums.txt" "$tmp_dir/checksums.txt"

(
	cd "$tmp_dir"
	if ! awk -v archive="$skill_name.tar.gz" '
		$2 == archive { line = $0; count++ }
		END { if (count != 1) exit 1; print line }
	' checksums.txt > selected-checksum.txt; then
		echo "Release checksum is missing or ambiguous for $skill_name.tar.gz." >&2
		exit 1
	fi
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -c selected-checksum.txt
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 -c selected-checksum.txt
	else
		echo "Neither sha256sum nor shasum is available for checksum verification." >&2
		exit 1
	fi
)

while IFS= read -r target; do
	parent="$(dirname "$target")"
	mkdir -p "$parent"
	rm -rf "$target"
	mkdir -p "$target"
	tar -xzf "$archive" -C "$target"
	echo "Installed Skill at $target"
done <<EOF
$target_list
EOF
