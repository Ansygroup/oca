#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

base_url="${NOCA_INSTALL_BASE_URL:-https://example.invalid/oca-private}"
version="${NOCA_INSTALL_VERSION:-latest}"
install_dir="${NOCA_INSTALL_DIR:-"$HOME/.local/bin"}"

case "$(uname -s)" in
	Linux) os="linux" ;;
	Darwin) os="darwin" ;;
	*) echo "Unsupported OS: $(uname -s). NOCA install artifacts currently support Linux and macOS only." >&2; exit 1 ;;
esac

case "${os}/$(uname -m)" in
	linux/x86_64|linux/amd64) arch="amd64" ;;
	linux/aarch64|linux/arm64) arch="arm64" ;;
	darwin/x86_64|darwin/amd64) arch="amd64" ;;
	darwin/aarch64|darwin/arm64) arch="arm64" ;;
	*) echo "Unsupported platform: ${os}/$(uname -m)" >&2; exit 1 ;;
esac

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

echo "Downloading NOCA ${version} for ${os}/${arch}..."
download "${release_url}/checksums.txt" "${tmp_dir}/checksums.txt"

if [ "$version" = "latest" ]; then
	if ! archive="$(awk -v platform="${os}_${arch}" '
		$2 ~ ("^noca_[0-9]+\\.[0-9]+\\.[0-9]+(-dev-v[0-9]+)?_" platform "\\.tar\\.gz$") {
			name = $2
			count++
		}
		END { if (count != 1) exit 1; print name }
	' "${tmp_dir}/checksums.txt")"; then
		echo "Release has no unique CLI archive for ${os}/${arch}; set NOCA_INSTALL_VERSION to a CLI release version." >&2
		exit 1
	fi
else
	archive="noca_${tag#v}_${os}_${arch}.tar.gz"
fi
download "${release_url}/${archive}" "${tmp_dir}/${archive}"

(
	cd "$tmp_dir"
	if ! awk -v archive="$archive" '
		$2 == archive { line = $0; count++ }
		END { if (count != 1) exit 1; print line }
	' checksums.txt > selected-checksum.txt; then
		echo "Release checksum is missing or ambiguous for $archive." >&2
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

tar -xzf "${tmp_dir}/${archive}" -C "$tmp_dir" noca
mkdir -p "$install_dir"
cp "${tmp_dir}/noca" "${install_dir}/noca"
chmod 0755 "${install_dir}/noca"

echo "Installed noca to ${install_dir}/noca"
case ":$PATH:" in
	*":${install_dir}:"*) ;;
	*) echo "Add ${install_dir} to PATH before running noca." ;;
esac
