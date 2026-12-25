#!/usr/bin/env python3
"""Download the pinned build inputs and verify each SHA-256 digest."""

import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import urllib.request


def download_bytes(url):
    if sys.platform == 'win32':
        # Windows PowerShell uses Windows certificate trust. Pass download data
        # as file arguments, never as PowerShell command text.
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / 'download'
            subprocess.run([
                'powershell.exe', '-NoProfile', '-NonInteractive', '-File',
                str(Path(__file__).with_name('download_windows.ps1')),
                '-Url', url, '-Destination', str(target),
            ], check=True)
            return target.read_bytes()
    with urllib.request.urlopen(url, timeout=120) as response:
        return response.read()


def fetch_sources(manifest, destination):
    destination.mkdir(parents=True, exist_ok=True)
    for name, source in manifest.items():
        target = destination / name
        if not target.exists() or hashlib.sha256(target.read_bytes()).hexdigest() != source['sha256']:
            data = download_bytes(source['url'])
            if hashlib.sha256(data).hexdigest() != source['sha256']:
                raise ValueError(f"SHA-256 mismatch for {name}")
            target.write_bytes(data)
        print(f"Verified {name} {source['version']}")


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('destination', type=Path)
    args = parser.parse_args()
    manifest = Path(__file__).resolve().parents[1] / 'security/native-sources.json'
    fetch_sources(json.loads(manifest.read_text()), args.destination)
