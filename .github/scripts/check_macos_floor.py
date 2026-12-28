#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when a macOS binary targets a newer macOS than FLOOR, the oldest we support.

Usage: check_macos_floor.py <binary>...

A Mach-O file states the oldest macOS it targets as its minos. A universal binary has
one for each architecture. Keep the script valid for Python 3.9, which Xcode ships.
"""

import re
import subprocess
import sys

FLOOR = (13, 3)
MINOS = re.compile(r"^\s*minos (\d+(?:\.\d+)*)$", re.MULTILINE)


def problems(build: str) -> list[str]:
    """Returns why a binary with the given vtool -show-build output misses the floor."""
    versions = [tuple(map(int, v.split("."))) for v in MINOS.findall(build)]
    if not versions:
        return ["states no minimum macOS version"]
    floor = ".".join(map(str, FLOOR))
    return [
        f"targets macOS {'.'.join(map(str, v))}, newer than the {floor} floor"
        for v in sorted(set(versions))
        if v > FLOOR
    ]


def main(binaries: list[str]) -> int:
    if not binaries:
        print("usage: check_macos_floor.py <binary>...", file=sys.stderr)
        return 2
    failed = False
    for binary in binaries:
        build = subprocess.check_output(["vtool", "-show-build", binary], text=True)
        for problem in problems(build):
            print(f"{binary} {problem}", file=sys.stderr)
            failed = True
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
