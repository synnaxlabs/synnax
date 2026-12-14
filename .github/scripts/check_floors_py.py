#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when a lowest resolution did not install each runtime dependency at its floor.

Usage: check_floors_py.py [pyproject.toml]

Run it in the package's environment. Another workspace member with a higher floor for
the same dependency lifts the resolution above the floor, so the lowest job would not
test the floor.
"""

import sys
import tomllib
from collections.abc import Callable
from importlib import metadata
from pathlib import Path

from packaging.requirements import Requirement
from packaging.version import Version


def problems(dependencies: list[str], installed: Callable[[str], str]) -> list[str]:
    """Returns each dependency whose installed version is not its floor."""
    found = []
    for line in dependencies:
        req = Requirement(line)
        if req.marker is not None and not req.marker.evaluate():
            continue
        floors = [Version(s.version) for s in req.specifier if s.operator == ">="]
        if not floors:
            continue
        version = installed(req.name)
        if Version(version) != max(floors):
            found.append(f"{req.name} is {version}, not its floor {max(floors)}")
    return found


def main(path: str) -> int:
    project = tomllib.loads(Path(path).read_text(encoding="utf-8"))["project"]
    found = problems(project.get("dependencies", []), metadata.version)
    for problem in found:
        print(f"::error::{problem}. Lower the floor that lifts it.", file=sys.stderr)
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1] if len(sys.argv) > 1 else "pyproject.toml"))
