#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Picks the surfaces that check.classify.yaml compares for a pull request.

    python3 pick_surfaces.py <base> <head>

A surface whose inputs did not change between base and head cannot change, so it needs
no compare job. Writes two outputs to GITHUB_OUTPUT: matrix, a JSON list of the matrix
entries of the changed surfaces, and same, the names of the other surfaces.
"""

import json
import os
import subprocess
import sys
from typing import Any

SCRIPT = ".github/scripts/surface.sh"
# surface and title match classify.SURFACES. go names the module to set up, and node
# and uv ask for those tools.
SURFACES: list[dict[str, Any]] = [
    {
        "surface": "oracle",
        "title": "Oracle schemas",
        "paths": ["schemas", "oracle", "x/go", "alamos/go", "licenses"],
        "go": "oracle/go.mod",
    },
    {
        "surface": "client-ts",
        "title": "TypeScript client API",
        "paths": [
            "client/ts",
            "x/ts",
            "freighter/ts",
            "alamos/ts",
            "configs",
            "pnpm-lock.yaml",
        ],
        "node": True,
    },
    {
        "surface": "console-state",
        "title": "Console saved state",
        "paths": [
            "console/src",
            "console/scripts",
            "console/vite.config.ts",
            "console/tsconfig.json",
            "console/package.json",
            "alamos/ts",
            "arc/ts",
            "client/ts",
            "configs",
            "drift",
            "freighter/ts",
            "lyra",
            "pluto",
            "x/ts",
            "pnpm-lock.yaml",
        ],
        "node": True,
    },
    {
        "surface": "client-py",
        "title": "Python client API",
        "paths": [
            "client/py",
            "scripts/surface_py.py",
            "scripts/pyproject.toml",
            "uv.lock",
        ],
        "uv": True,
    },
    {
        "surface": "client-py-cli",
        "title": "Python client CLI",
        "paths": [
            "client/py",
            "scripts/surface_py_cli.py",
            "scripts/pyproject.toml",
            "uv.lock",
        ],
        "uv": True,
    },
    {
        "surface": "client-py-state",
        "title": "Python client saved state",
        "paths": [
            "client/py",
            "scripts/surface_py_state.py",
            "scripts/pyproject.toml",
            "uv.lock",
        ],
        "uv": True,
    },
    {
        "surface": "core",
        "title": "Core flags and config keys",
        "paths": [
            "core",
            "x/go",
            "alamos/go",
            "arc/go",
            "cesium",
            "freighter/go",
            "gorp",
        ],
        "go": "core/go.mod",
    },
    # The Core builds its service commands for Windows only.
    {
        "surface": "core-windows",
        "title": "Core commands and flags on Windows",
        "paths": ["core/cmd"],
        "go": "core/go.mod",
    },
    {
        "surface": "driver",
        "title": "Driver commands and config keys",
        "paths": ["driver", "client/cpp", "scripts/surface_driver.py"],
        "uv": True,
    },
    {
        "surface": "client-cpp",
        "title": "C++ client API",
        "paths": ["client/cpp", "scripts/surface_cpp.py"],
        "uv": True,
    },
]


def changed(base: str, head: str, paths: list[str]) -> bool:
    """Reports whether any of paths differs between base and head."""
    cmd = ["git", "diff", "--quiet", base, head, "--", *paths, SCRIPT]
    result = subprocess.run(cmd)
    if result.returncode > 1:
        raise subprocess.CalledProcessError(result.returncode, cmd)
    return result.returncode == 1


def pick(base: str, head: str) -> tuple[list[dict[str, Any]], list[str]]:
    """Returns the matrix entries of the changed surfaces and the names of the rest."""
    touched, same = [], []
    for entry in SURFACES:
        if changed(base, head, entry["paths"]):
            touched.append(entry)
        else:
            same.append(entry["surface"])
    return touched, same


def main() -> None:
    base, head = sys.argv[1:]
    touched, same = pick(base, head)
    with open(os.environ["GITHUB_OUTPUT"], "a") as f:
        f.write(f"matrix={json.dumps(touched, separators=(',', ':'))}\n")
        f.write(f"same={' '.join(same)}\n")


if __name__ == "__main__":
    main()
