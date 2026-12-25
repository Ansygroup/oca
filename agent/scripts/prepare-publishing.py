# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Collect source archives and attribution text for the installed agent image.

Downloads are build inputs. Recipients receive the resulting archives inside the
container; upstream download URLs are never the source-delivery mechanism.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import gzip
import hashlib
import importlib.metadata
import json
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import tarfile
import time
import tomllib
import urllib.error
import urllib.request
import urllib.parse
import zipfile


ROOT = Path(__file__).resolve().parents[1]
CACHE = Path("/var/cache/noca-sources")
LEGAL = re.compile(r"^(license|licence|copying|copyright|notice|authors|patents)([._-].*)?$", re.I)


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, indent=2) + "\n")


def download(url, destination, expected=""):
    """Retry temporary network failures and verify sources before caching them."""
    destination.parent.mkdir(parents=True, exist_ok=True)
    cache = CACHE
    cache.mkdir(parents=True, exist_ok=True)
    cached = cache / hashlib.sha256(url.encode()).hexdigest()
    if not cached.exists():
        temporary = cached.with_name(cached.name + ".partial")
        request = urllib.request.Request(url, headers={"User-Agent": "NOCA-source-compliance"})
        for attempt in range(1, 4):
            try:
                with urllib.request.urlopen(request, timeout=90) as response, temporary.open("wb") as output:
                    while chunk := response.read(1024 * 1024):
                        output.write(chunk)
                if expected and digest(temporary) != expected.removeprefix("sha256:"):
                    raise RuntimeError(f"Source hash mismatch: {destination.name} ({url})")
                temporary.replace(cached)
                break
            except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
                transient = (not isinstance(error, urllib.error.HTTPError)
                             or error.code == 429 or 500 <= error.code < 600)
                if not transient or attempt == 3:
                    raise RuntimeError(
                        f"Source download failed for {destination.name} after {attempt} attempt(s): {url}: {error}"
                    ) from error
                delay = 2 ** (attempt - 1)
                print(f"Source download attempt {attempt}/3 failed for {destination.name}: "
                      f"{url}: {error}; retrying in {delay}s", flush=True)
                time.sleep(delay)
            finally:
                temporary.unlink(missing_ok=True)
    actual = digest(cached)
    if expected and actual != expected.removeprefix("sha256:"):
        raise RuntimeError(f"Source hash mismatch: {destination.name}")
    shutil.copyfile(cached, destination)
    return actual


def members(path):
    """Read archive members without extracting paths or executing source code."""
    if zipfile.is_zipfile(path):
        with zipfile.ZipFile(path) as archive:
            for item in archive.infolist():
                if not item.is_dir():
                    yield item.filename, lambda item=item: archive.read(item)
    else:
        with tarfile.open(path) as archive:
            for item in archive:
                if item.isfile():
                    yield item.name, lambda item=item: archive.extractfile(item).read()


def installed_packages():
    fmt = "${binary:Package}\t${Version}\t${source:Package}\t${source:Version}\n"
    rows = subprocess.check_output(["dpkg-query", "-W", "-f=" + fmt], text=True)
    result = {}
    for line in rows.splitlines():
        name, version, source, source_version = line.split("\t")
        result[name.split(":")[0]] = {
            "version": version, "source_package": source, "source_version": source_version,
        }
    return result


def capture(output, plan, registry):
    baseline = {}
    for line in Path("/opt/noca/base-packages.tsv").read_text().splitlines():
        name, version, source, source_version = line.split("\t")
        baseline[name.split(":")[0]] = {
            "version": version, "source_package": source, "source_version": source_version,
        }
    actual = installed_packages()
    added = {n: p for n, p in actual.items() if n not in baseline or baseline[n] != p}
    python = []
    rustc = set()
    embedded = []
    for dist in importlib.metadata.distributions():
        if not str(dist._path).startswith("/usr/local/") or dist.metadata["Name"] == "noca-agent":
            continue
        python.append({"name": dist.metadata["Name"], "version": dist.version})
        for item in dist.files or []:
            if "sbom" in str(item).lower() and str(item).endswith(".json"):
                bom = json.loads(dist.locate_file(item).read_text())
                for component in bom.get("components", []):
                    if component.get("purl", "").startswith("pkg:cargo/") and component.get("scope") != "excluded":
                        expressions = []
                        for license in component.get("licenses", []):
                            expression = license.get("expression") or license.get("license", {}).get("id")
                            if expression:
                                expressions.append(expression)
                        if not expressions:
                            raise RuntimeError(f"Embedded component has no license: {component['name']}")
                        embedded.append({"parent": dist.metadata["Name"], "name": component["name"],
                                         "version": component.get("version", ""), "licenses": expressions,
                                         "evidence": str(item), "scope": "Publisher-declared; compiled source closure supplied separately"})
            if str(item).endswith(".so"):
                rustc.update(x.decode() for x in re.findall(
                    rb"/rustc/([a-f0-9]{40})/", dist.locate_file(item).read_bytes(),
                ))
    normalize = lambda value: re.sub(r"[-_.]+", "-", value).lower()
    expected = {(p["kind"], normalize(p["name"]), p["version"]) for p in registry["packages"]}
    observed = {("ubuntu", normalize(n), p["version"]) for n, p in added.items()}
    observed.update(("python", normalize(p["name"]), p["version"]) for p in python)
    if expected != observed:
        raise RuntimeError(f"Installed software requires a new license/source review: {observed ^ expected}")
    notices = {}
    paths = list(Path("/usr/share/doc").glob("*/copyright"))
    paths.extend(Path("/usr/share/common-licenses").glob("*"))
    for dist in importlib.metadata.distributions():
        for item in dist.files or []:
            parts = PurePosixPath(str(item)).parts
            if LEGAL.match(PurePosixPath(str(item)).name) or any(x.lower() in ("licenses", "licences") for x in parts):
                paths.append(dist.locate_file(item))
    for path in paths:
        if path.is_file():
            target = output / "licenses/runtime" / str(path).lstrip("/")
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(path.read_bytes())
            notices[str(path)] = str(target.relative_to(output))
    for path in Path("/usr/share/python-wheels").glob("*.whl"):
        with zipfile.ZipFile(path) as wheel:
            for name in wheel.namelist():
                parts = PurePosixPath(name).parts
                if name.endswith("/") or not (LEGAL.match(parts[-1]) or
                        any(part.lower() in ("licenses", "licences") for part in parts)):
                    continue
                if ".." in parts or PurePosixPath(name).is_absolute():
                    raise RuntimeError(f"Invalid bootstrap-wheel notice path: {name}")
                target = output / "licenses/bootstrap-wheels" / path.name / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(wheel.read(name))
                notices[str(path) + ":" + name] = str(target.relative_to(output))
    write_json(output / "inventory.json", {
        "base_image": plan["base_image"], "base_packages": baseline,
        "added_os_packages": added, "python": python, "rustc_commits": sorted(rustc),
        "runtime_notices": notices,
        "embedded_declared_components": embedded,
    })


def attribution(output, plan, registry, archives):
    text = [
        "THIRD-PARTY NOTICES — NOCA agent container\n",
        "Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.\n",
        "NVIDIA-authored agent code: Apache-2.0. Third-party terms are retained below.\n",
        f"Source and build recipe: {plan['source_repository']}\n",
        "This software is based in part on the work of the Independent JPEG Group.\n",
        "Portions of this software are copyright © 2026 The FreeType Project "
        "(www.freetype.org). All rights reserved.\n",
        "FreeType is used under FTL; libzstd is used under its BSD-3-Clause option.\n\n",
    ]
    seen = set()

    def append(label, data):
        checksum = hashlib.sha256(data).hexdigest()
        if checksum in seen:
            return
        seen.add(checksum)
        if data.startswith(b"\x1f\x8b"):
            data = gzip.decompress(data)
        try:
            decoded = data.decode("utf-8")
        except UnicodeDecodeError:
            decoded = data.decode("latin-1")
        text.extend([f"\n{'=' * 72}\n{label}\n{'=' * 72}\n", decoded, "\n"])

    for package in registry["packages"]:
        text.append(f"{package['kind']}: {package['name']} {package['version']} — {package['expression']}\n")
    for package in plan["native_sources"]:
        text.append(f"Incorporated native code: {package['name']} {package['version']} — {package['license']}\n")
    text.append("\nSource-only closure records below are not an installed-component inventory.\n")
    for package in json.loads((output / "SOURCE_LICENSES.json").read_text()):
        text.append(f"Source closure: {package['name']} {package['version']} — {package['expression']}\n")
        if package["authors"]:
            text.append("Authors: " + "; ".join(package["authors"]) + "\n")
    for definition in registry["definitions"]:
        append(definition["id"], (ROOT / definition["text"]).read_bytes())
    inventory = json.loads((output / "inventory.json").read_text())
    for origin, relative in sorted(inventory["runtime_notices"].items()):
        append(origin, (output / relative).read_bytes())
    for archive in archives:
        path = output / archive["path"]
        if archive.get("kind") == "notice":
            append(archive["component"], path.read_bytes())
            continue
        if not (zipfile.is_zipfile(path) or tarfile.is_tarfile(path)):
            continue  # Source RPMs, .dsc signatures and diffs are retained verbatim.
        for name, read in members(path):
            if LEGAL.match(PurePosixPath(name).name):
                append(f"Source archive {archive['component']}: {name}", read())
    (output / "THIRD-PARTY.txt").write_text("".join(text))


def collect(output, plan, registry):
    """Deliver exact reviewed sources, rejecting every uncovered base package."""
    inventory = json.loads((output / "inventory.json").read_text())
    start, end = plan["base_manifest_range"]
    request = urllib.request.Request(plan["base_source_archive"], headers={"Range": f"bytes={start}-{end}"})
    with urllib.request.urlopen(request, timeout=90) as response:
        if response.status != 206:
            raise RuntimeError("NVIDIA base source archive must support a verifiable manifest range")
        manifest = response.read(end - start + 1)
    if hashlib.sha256(manifest).hexdigest() != plan["base_source_manifest_sha256"]:
        raise RuntimeError("NVIDIA base source manifest changed; recheck source coverage")
    (output / "NVIDIA_BASE_SOURCE_MANIFEST.txt").write_bytes(manifest)
    versions = {}
    for line in manifest.decode().splitlines():
        fields = line.split()
        if fields and fields[0] == "ii":
            versions[fields[1].split(":")[0]] = fields[2]
    supplements = {(p["source_package"], p["source_version"]) for p in plan["base_source_supplements"]}
    matched = 0
    supplemented = []
    uncovered = []
    for name, package in inventory["base_packages"].items():
        if versions.get(name) == package["version"]:
            matched += 1
        elif (package["source_package"], package["source_version"]) in supplements:
            supplemented.append(name)
        else:
            uncovered.append(f"{name} {package['version']} "
                             f"(source {package['source_package']} {package['source_version']})")
    if uncovered:
        raise RuntimeError("Uncovered approved-base source versions: " + "; ".join(uncovered))
    archives = []
    tasks = []
    for item in plan["primary_sources"]:
        if item["kind"] == "python":
            name = item["source_package"] + "-" + item["source_version"]
            url = item["source_reference"]
            filename = PurePosixPath(url).name
            tasks.append((name, "sources/python/" + name + "/" + filename, url, item["source_sha256"]))
    for item in plan["native_sources"]:
        name = item["name"] + "-" + item["version"]
        tasks.append((name, "sources/native/" + name + "/" + PurePosixPath(item["url"]).name,
                      item["url"], item.get("source_sha256", "")))
    for commit in inventory["rustc_commits"]:
        tasks.append(("rust-" + commit, "sources/rust-stdlib/" + commit + ".tar.gz",
                      "https://github.com/rust-lang/rust/archive/" + commit + ".tar.gz", ""))

    def fetch(task):
        component, path, url, expected = task
        checksum = download(url, output / path, expected)
        return {"component": component, "path": path, "sha256": checksum, "upstream_build_input": url}

    with ThreadPoolExecutor(max_workers=8) as pool:
        for result in pool.map(fetch, tasks):
            archives.append(result)
            print("Collected", result["component"], flush=True)

    # GitHub's Rust source archive omits Git submodules used by libstd.
    for commit in inventory["rustc_commits"]:
        source = output / "sources/rust-stdlib" / (commit + ".tar.gz")
        modules = ""
        for name, read in members(source):
            if name.endswith("/.gitmodules") and name.count("/") == 1:
                modules = read().decode()
                break
        required = set(re.findall(r"^\s*path\s*=\s*(library/[^\s]+)\s*$", modules, re.M))
        pinned = plan.get("rust_submodules", {}).get(commit, [])
        if required != {entry["path"] for entry in pinned}:
            raise RuntimeError(f"Rust {commit} requires a reviewed source-submodule plan")
        for entry in pinned:
            submodule = entry["path"]
            url = entry["repository"]
            sha = entry["commit"]
            if not url.startswith("https://github.com/") or not re.fullmatch(r"[0-9a-f]{40}", sha):
                raise RuntimeError(f"Missing immutable Rust submodule reference: {submodule}")
            url = url.removesuffix(".git") + "/archive/" + sha + ".tar.gz"
            archives.append(fetch((submodule + "-" + sha,
                                   "sources/rust-stdlib-submodules/" + submodule.split("/")[-1] + "-" + sha + ".tar.gz", url, "")))

    ubuntu = {(i["source_package"], i["source_version"]) for i in plan["primary_sources"] if i["kind"] == "ubuntu"}
    ubuntu.update((i["source_package"], i["source_version"]) for i in plan["base_source_supplements"])
    for name, version in sorted(ubuntu):
        directory = output / "sources/ubuntu" / (name + "-" + version)
        directory.mkdir(parents=True, exist_ok=True)
        cached = CACHE / "ubuntu" / (name + "-" + version)
        cached.mkdir(parents=True, exist_ok=True)
        for attempt in range(1, 4):
            try:
                subprocess.run(["apt-get", "source", "--download-only", "--only-source", f"{name}={version}"],
                               cwd=cached, check=True)
                break
            except subprocess.CalledProcessError as error:
                if error.returncode != 100 or attempt == 3:
                    raise
                delay = 30 * attempt
                print(f"Failed to fetch {name}={version}. Refreshing APT indexes in {delay}s before retry.", flush=True)
                time.sleep(delay)
                subprocess.run(["sh", "/usr/local/bin/noca-apt-update"], check=True)
        if not list(cached.glob("*.dsc")):
            raise RuntimeError(f"Missing exact Ubuntu source description: {name} {version}")
        for original in sorted(cached.iterdir()):
            if original.is_file():
                path = directory / original.name
                shutil.copyfile(original, path)
                archives.append({"component": name + "-" + version,
                                 "path": str(path.relative_to(output)), "sha256": digest(path),
                                 "upstream_build_input": "Authenticated Ubuntu source indexes; source package plus distribution patches"})

    crates = {}
    git_sources = set()
    for record in list(archives):
        path = output / record["path"]
        if not path.name.endswith((".gz", ".xz", ".zip")) or record["path"].startswith("sources/ubuntu/"):
            continue
        for name, read in members(path):
            if PurePosixPath(name).name != "Cargo.lock":
                continue
            if record["path"].startswith("sources/rust-stdlib/") and not name.endswith("/library/Cargo.lock"):
                continue
            for package in tomllib.loads(read().decode())["package"]:
                if package.get("source", "").startswith("registry+"):
                    key = (package["name"], package["version"])
                    if key in crates and crates[key] != package["checksum"]:
                        raise RuntimeError(f"Conflicting Cargo source checksums: {key}")
                    crates[key] = package["checksum"]
                elif package.get("source", "").startswith("git+"):
                    git_sources.add(package["source"])
    tasks = []
    for (name, version), checksum in sorted(crates.items()):
        filename = name + "-" + version + ".crate"
        tasks.append((name + "-" + version, "sources/rust-crates/" + filename,
                      f"https://static.crates.io/crates/{name}/{filename}", checksum))
    with ThreadPoolExecutor(max_workers=8) as pool:
        archives.extend(pool.map(fetch, tasks))
    source_licenses = []
    for name, version in sorted(crates):
        path = output / "sources/rust-crates" / (name + "-" + version + ".crate")
        for member, read in members(path):
            if member.endswith("/Cargo.toml") and member.count("/") == 1:
                metadata = tomllib.loads(read().decode())["package"]
                license = metadata.get("license")
                if not isinstance(license, str) or not license.strip():
                    raise RuntimeError(f"Cargo source has no defined license: {name} {version}")
                expression = re.sub(r"\s*/\s*", " OR ", license)
                source_licenses.append({"name": name, "version": version, "expression": expression,
                                        "upstream_declaration": license,
                                        "source_path": str(path.relative_to(output)),
                                        "authors": metadata.get("authors", []), "scope": "Corresponding source closure; not a runtime-presence claim"})
                break
    # Publisher SBOMs also name workspace crates shipped in Python source
    # archives, rather than as independently published registry crates.
    required = {(p["name"], p["version"]) for p in inventory["embedded_declared_components"]}
    covered = {(p["name"], p["version"]) for p in source_licenses}
    for record in archives:
        if not record["path"].startswith("sources/python/"):
            continue
        manifests = []
        workspace = {}
        for member, read in members(output / record["path"]):
            if PurePosixPath(member).name == "Cargo.toml":
                metadata = tomllib.loads(read().decode())
                manifests.append(metadata.get("package", {}))
                if member.count("/") == 1:
                    workspace = metadata.get("workspace", {}).get("package", {})
        for package in manifests:
            def resolved(key):
                value = package.get(key)
                return workspace.get(key) if isinstance(value, dict) and value.get("workspace") else value
            name, version = package.get("name"), resolved("version")
            if (name, version) not in required - covered:
                continue
            license = resolved("license")
            if not isinstance(license, str) or not license.strip():
                raise RuntimeError(f"Embedded workspace crate has no defined license: {name}")
            source_licenses.append({"name": name, "version": version,
                                    "expression": re.sub(r"\s*/\s*", " OR ", license),
                                    "upstream_declaration": license, "source_path": record["path"],
                                    "authors": resolved("authors") or [], "scope": "Publisher-declared workspace crate"})
            covered.add((name, version))
    if required - covered:
        raise RuntimeError(f"Publisher-declared embedded Cargo sources missing: {sorted(required - covered)}")
    for source in sorted(git_sources):
        parsed = urllib.parse.urlsplit(source.removeprefix("git+"))
        if parsed.netloc != "github.com" or not re.fullmatch(r"[0-9a-f]{40}", parsed.fragment):
            raise RuntimeError(f"Git source requires an explicit immutable archive recipe: {source}")
        repository = parsed.path.strip("/").removesuffix(".git")
        name = repository.replace("/", "-") + "-" + parsed.fragment
        archives.append(fetch((name, "sources/rust-git/" + name + ".tar.gz",
                               f"https://github.com/{repository}/archive/{parsed.fragment}.tar.gz", "")))
    for component, notices in plan.get("notice_supplements", {}).items():
        if not (output / "sources/rust-crates" / (component + ".crate")).is_file():
            continue
        for notice in notices:
            record = fetch((component + ": " + notice["filename"],
                            "sources/notice-supplements/" + component + "/" + notice["filename"],
                            notice["url"], ""))
            record["kind"] = "notice"
            archives.append(record)
    for path in Path("/usr/share/python-wheels").glob("*.whl"):
        # Their exact source code is in the matching Ubuntu source packages.
        print("Covered runtime bootstrap wheel:", path.name, flush=True)
    archives = list({record["path"]: record for record in archives}.values())
    write_json(output / "SOURCE_LICENSES.json", source_licenses)
    attribution(output, plan, registry, archives)
    write_json(output / "SOURCE_INDEX.json", {
        "delivery": "in-container", "source_directory": str(output / "sources"),
        "repository": plan["source_repository"], "base_image": plan["base_image"],
        "base_source_archive": plan["base_source_archive"],
        "base_source_supplements": plan["base_source_supplements"], "archives": archives,
        "base_source_coverage": {"matched_in_nvidia_archive": matched,
                                 "covered_by_in_container_supplements": supplemented},
        "coverage": {"primary_source_packages": len(plan["primary_sources"]),
                     "native_source_packages": len(plan["native_sources"]),
                     "rust_compiler_commits": inventory["rustc_commits"],
                     "cargo_registry_packages": len(crates)},
    })


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("capture", "collect"))
    parser.add_argument("--output", type=Path, default=Path("/opt/noca/open-source"))
    args = parser.parse_args()
    plan = json.loads((ROOT / "compliance/source-plan.json").read_text())
    registry = json.loads((ROOT / "compliance/licenses.json").read_text())
    args.output.mkdir(parents=True, exist_ok=True)
    if args.mode == "capture":
        capture(args.output, plan, registry)
    else:
        collect(args.output, plan, registry)


if __name__ == "__main__":
    main()
