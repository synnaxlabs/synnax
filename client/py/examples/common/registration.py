#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The prompts and output of the example scripts that delete hardware from Synnax."""

import sys
from collections.abc import Callable, Sequence
from typing import NoReturn

_RULE = "=" * 70


def _exit(lines: Sequence[str], code: int) -> NoReturn:
    for line in [*lines, _RULE]:
        print(line)
    sys.exit(code)


def delete[R](
    *,
    title: str,
    noun: str,
    name: str,
    details: Sequence[str],
    find: Callable[[], R | None],
    describe: Callable[[R], Sequence[str]],
    remove: Callable[[R], None],
    deleted: Sequence[str],
) -> NoReturn:
    """Deletes the hardware that find returns once the user confirms, then exits.
    describe gives the lines that show the hardware before the prompt, and deleted
    gives the lines to print after the delete.
    """
    for line in [_RULE, title, _RULE, *details, ""]:
        print(line)
    found = find()
    if found is None:
        _exit(
            [
                f"✓ {noun.capitalize()} not found - nothing to delete.",
                "",
                f"The {noun} is already disconnected from Synnax.",
            ],
            0,
        )
    for line in [f"{noun.capitalize()} found:", *describe(found), ""]:
        print(line)
    print(f"Are you sure you want to delete this {noun}? [Y/N]: ", end="", flush=True)
    try:
        response = input().strip().lower()
    except (KeyboardInterrupt, EOFError):
        print("\n")
        response = "n"
    if response not in ("y", "yes"):
        _exit(["", f"Deletion cancelled - {noun} preserved."], 0)
    print()
    print(f"Deleting {noun}...")
    try:
        remove(found)
    except Exception as e:
        _exit(
            [
                f"✗ Failed to delete {noun}: {e}",
                "",
                "Please try deleting manually in the Synnax Console:",
                "1. Open Synnax Console",
                "2. Go to Resources → Devices",
                f"3. Find '{name}' and delete it",
            ],
            1,
        )
    _exit([f"✓ {noun.capitalize()} deleted successfully!", *deleted], 0)
