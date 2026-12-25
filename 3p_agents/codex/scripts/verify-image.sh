#!/usr/bin/env bash
set -euo pipefail

# Verify installed runtime code; only tests are mounted from the source tree.
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="${1:-noca-codex:local}"
platform="${PLATFORM:-$(docker image inspect "$image" --format '{{.Os}}/{{.Architecture}}')}"
docker run --rm --init --platform "$platform" --entrypoint /bin/bash \
    -v "$root/tests:/app/tests:ro" -w /app "$image" -ec '
    python -m pip check
    codex --version
    python - << "PY"
import hashlib
from importlib.metadata import distribution
import json
from pathlib import Path
import subprocess

records = json.loads(Path("third_party/LICENSE_SOURCES.json").read_text())
for record in records:
    assert hashlib.sha256(Path(record["path"]).read_bytes()).hexdigest() == record["sha256"], record["path"]
version = next(record["version"] for record in records if record["package"] == "@openai/codex")
assert subprocess.check_output(["codex", "--version"], text=True).strip() == "codex-cli " + version
dependencies = json.loads(Path("third_party/DEPENDENCY_LICENSES.json").read_text())
for record in dependencies:
    dependency = distribution(record["package"])
    assert dependency.version == record["version"], record["package"]
    installed = next(path for path in dependency.files if str(path).endswith(record["installed_license_suffix"]))
    assert hashlib.sha256(dependency.locate_file(installed).read_bytes()).hexdigest() == record["sha256"], record["package"]
package = distribution("noca-agent-harnesses")
assert package.metadata["License-Expression"] == "Apache-2.0"
for relative in ["LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md", "third_party/LICENSE_SOURCES.json", "third_party/DEPENDENCY_LICENSES.json"] + [record["path"] for record in records]:
    installed = next(path for path in package.files if str(path).endswith(".dist-info/licenses/" + relative))
    assert package.locate_file(installed).read_bytes() == Path(relative).read_bytes(), relative
print("Codex and dependency versions, license hashes, and installed wheel notices verified.")
PY
    python run_with_harness.py --help >/dev/null
    for command in noca-browser noca-computer noca-terminal noca-service noca-task noca-feedback noca-progress; do
        "$command" --help >/dev/null
    done
    python -c "import importlib.util; from noca_agent.store import Store; assert importlib.util.find_spec(\"nemocua_agent\") is None; assert importlib.util.find_spec(\"pytest\") is None"
    python -m venv --system-site-packages /tmp/verification
    /tmp/verification/bin/pip -q install "pytest>=8.2.0"
    /tmp/verification/bin/python -m pytest tests -q -p no:cacheprovider
    '
