#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The prompts and output of the example scripts that connect hardware to Synnax and
delete it from Synnax.
"""

import sys
from collections.abc import Callable, Sequence
from typing import NoReturn

_RULE = "=" * 70


def _exit(lines: Sequence[str], code: int) -> NoReturn:
    for line in [*lines, _RULE]:
        print(line)
    sys.exit(code)


def _answer(prompt: str) -> str:
    print(f"{prompt} [Y/N]: ", end="", flush=True)
    try:
        return input().strip().lower()
    except (KeyboardInterrupt, EOFError):
        print("\n")
        return "n"


def connect[R](
    *,
    title: str,
    noun: str,
    target: str,
    details: Sequence[str],
    find: Callable[[], R | None],
    describe: Callable[[R], Sequence[str]],
    create: Callable[[], Sequence[str]],
    manual: Sequence[str],
) -> NoReturn:
    """Connects the hardware with create once the user confirms, then exits. find gives
    the hardware when it is already connected, and describe gives the lines that show
    it. create gives the lines that show the new hardware. manual gives the Console
    steps to print when the user declines or create fails.
    """
    for line in [_RULE, title, _RULE, *details, ""]:
        print(line)
    found = find()
    if found is not None:
        _exit(
            [
                f"✓ {noun.capitalize()} already connected!",
                *describe(found),
                "",
                f"No action needed - {noun} is ready to use.",
            ],
            0,
        )
    print(f"{noun.capitalize()} not found")
    print()
    if _answer("Would you like to connect automatically?") in ("", "y", "yes"):
        print()
        print(f"Connecting to {target}...")
        try:
            created = create()
        except Exception as e:
            print(f"✗ Failed to connect {noun}: {e}")
            print()
            print("Please try connecting manually (see instructions below).")
        else:
            _exit(
                [
                    f"✓ {noun.capitalize()} connected successfully!",
                    *created,
                    "",
                    f"{noun.capitalize()} is ready to use.",
                ],
                0,
            )
    _exit(
        ["", "To connect manually:", "1. Open the Synnax Console", *manual],
        1,
    )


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
    if _answer(f"Are you sure you want to delete this {noun}?") not in ("y", "yes"):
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
