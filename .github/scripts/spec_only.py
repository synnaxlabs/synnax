#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints whether a change touches only unit tests.

    python3 spec_only.py <base>

Compares the base commit with HEAD and prints true when every changed file is a unit
test outside integration/, else false. No unit test is part of a build, so a merge
group that changes only unit tests skips integration. A spec that integration runs does
not count as a unit test. An empty base or an empty diff prints false.
"""

import sys
from pathlib import PurePosixPath

import git

SUFFIXES = ("_test.go", "_test.cpp", ".spec.ts", ".spec.tsx")
# The Console spec that test.integration.yaml runs against a Core with its Driver.
INTEGRATION_SPEC = "console/src/feature/project/sample.desktop.browser.spec.ts"


def is_spec(path: str) -> bool:
    """Returns True if path is a unit test that integration does not run."""
    if path.startswith("integration/") or path == INTEGRATION_SPEC:
        return False
    name = PurePosixPath(path).name
    return name.endswith(SUFFIXES) or (
        name.startswith("test_") and name.endswith(".py")
    )


def spec_only(paths: list[str]) -> bool:
    """Returns True if paths is not empty and holds only unit tests."""
    return len(paths) > 0 and all(is_spec(p) for p in paths)


def main(argv: list[str]) -> None:
    base = argv[1]
    if not base:
        print("false")
        return
    print(str(spec_only(git.changed(base, "HEAD"))).lower())


if __name__ == "__main__":
    main(sys.argv)
