#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Relocks the workspace so the package in the current directory gets the newest
release or pre-release of each runtime dependency, transitive ones too.

Usage: relock_newest_py.py

An override removes every bound on the direct runtime dependencies of the published
packages, so a cap in an unpublished member or a dev tool does not hide a next major.
The override also drops exact pins, such as the one the OpenTelemetry SDK sets on the
API, so each locked package that depends on an overridden name moves to its newest
version too. Releases under a day old are skipped, as one can still be uploading its
wheels. It rewrites the root pyproject.toml and uv.lock, so run it only in a CI
checkout.
"""

import re
import subprocess
import sys
import tomllib
from collections.abc import Callable, Iterable
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
PUBLISHED = ("alamos/py", "client/py", "freighter/py", "x/py")
NAME = re.compile(r"[A-Za-z0-9._-]+")
TABLE = "\n[tool.uv]\n"
EXPORT = [
    "uv",
    "export",
    "--frozen",
    "--no-dev",
    "--no-emit-workspace",
    "--no-hashes",
    "--no-header",
    "--no-annotate",
]

# Runs a command and returns its output when capture is set.
Run = Callable[[list[str], bool], str]


def _load(path: Path) -> dict[str, Any]:
    return tomllib.loads(path.read_text())


def runtime_names(root: Path) -> set[str]:
    """Returns the third-party runtime dependencies that the published packages list."""
    internal = set(_load(root / "pyproject.toml")["tool"]["uv"]["sources"])
    names = set()
    for package in PUBLISHED:
        project = _load(root / package / "pyproject.toml")["project"]
        for requirement in project["dependencies"]:
            match = NAME.match(requirement)
            if match is None:
                raise ValueError(f"{package} lists an unreadable '{requirement}'.")
            if match[0] not in internal:
                names.add(match[0])
    return names


def add_overrides(pyproject: str, names: Iterable[str]) -> str:
    """Returns the root pyproject.toml with an override that removes each name's
    bounds."""
    if "override-dependencies" in pyproject:
        raise ValueError("The root pyproject.toml already sets override-dependencies.")
    if pyproject.count(TABLE) != 1:
        raise ValueError("The root pyproject.toml needs exactly one [tool.uv] table.")
    overrides = ", ".join(f'"{name}"' for name in sorted(names))
    return pyproject.replace(TABLE, f"{TABLE}override-dependencies = [{overrides}]\n")


def dependents(lock: str, names: Iterable[str]) -> set[str]:
    """Returns the locked registry packages that depend on any of names."""
    wanted = set(names)
    return {
        package["name"]
        for package in tomllib.loads(lock).get("package", [])
        if "registry" in package.get("source", {})
        and any(d["name"] in wanted for d in package.get("dependencies", []))
    }


def _run(command: list[str], capture: bool) -> str:
    result = subprocess.run(command, check=True, capture_output=capture, text=True)
    return result.stdout or ""


def main(root: Path = ROOT, run: Run = _run) -> int:
    names = runtime_names(root)
    if not names:
        print("The published packages list no runtime dependencies.", file=sys.stderr)
        return 1
    locked = {
        m[0] for line in run(EXPORT, True).splitlines() if (m := NAME.match(line))
    }
    if not locked:
        print("uv export listed no runtime dependencies.", file=sys.stderr)
        return 1
    pyproject = root / "pyproject.toml"
    pyproject.write_text(add_overrides(pyproject.read_text(), names))
    print(f"Removed the bounds on {', '.join(sorted(names))}.")
    upgrades = []
    for name in sorted(locked | dependents((root / "uv.lock").read_text(), names)):
        upgrades += ["--upgrade-package", name, "--prerelease-package", f"{name}=allow"]
    run(["uv", "lock", "--exclude-newer", "1 day", *upgrades], False)
    return 0


if __name__ == "__main__":
    sys.exit(main())
