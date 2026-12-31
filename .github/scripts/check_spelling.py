#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when a line that a change adds holds a word that CSpell does not know.

    python3 check_spelling.py <base>

CSpell reads whole files, so on its own it also reports the words that a file had before
the change. This script lints each file with added lines between <base> and HEAD, and
keeps the issues on those lines. It prints them, and exits with status 1 when there are
any.
"""

import re
import subprocess
import sys
from collections.abc import Callable

HUNK = re.compile(r"^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@")
ISSUE = re.compile(r"^(.+?):(\d+):\d+ - ")

Lint = Callable[[list[str]], subprocess.CompletedProcess[str]]


def added_lines(base: str) -> dict[str, set[int]]:
    """Returns the numbers of the lines that HEAD adds to each file since base. A moved
    file has only its edited lines."""
    diff = subprocess.run(
        [
            *("git", "-c", "core.quotePath=false", "diff", "--unified=0", "--no-color"),
            *("--find-renames", "--src-prefix=a/", "--dst-prefix=b/", base, "HEAD"),
        ],
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        check=True,
    ).stdout
    files: dict[str, set[int]] = {}
    path = ""
    # The lines left in the current hunk, whose text can look like a header.
    left = 0
    for line in diff.split("\n"):
        if left > 0:
            # The marker of a missing newline at the end of a file is not a line.
            left -= not line.startswith("\\")
        elif line.startswith("+++ b/"):
            # Git ends a path that has a space with a tab.
            path = line.removeprefix("+++ b/").rstrip("\t")
        elif match := HUNK.match(line):
            start, count = int(match[2]), int(match[3] or 1)
            left = int(match[1] or 1) + count
            files.setdefault(path, set()).update(range(start, start + count))
    return {path: lines for path, lines in files.items() if lines}


def cspell(paths: list[str]) -> subprocess.CompletedProcess[str]:
    """Lints paths with the CSpell of the workspace."""
    return subprocess.run(
        ["pnpm", "--silent", "check-spelling", "--no-color", "--file-list", "stdin"],
        input="\n".join(paths),
        stdout=subprocess.PIPE,
        text=True,
    )


def check(base: str, lint: Lint = cspell) -> list[str]:
    """Returns the spelling issues on the lines added since base."""
    added = added_lines(base)
    if not added:
        return []
    result = lint(list(added))
    issues = [
        (match, line)
        for line in result.stdout.splitlines()
        if (match := ISSUE.match(line))
    ]
    # CSpell also exits with 1 when it cannot run, and then it reports no issue.
    if result.returncode != 0 and not issues:
        raise RuntimeError(f"cspell exited with status {result.returncode}")
    return [line for match, line in issues if int(match[2]) in added[match[1]]]


def main() -> int:
    issues = check(sys.argv[1])
    for issue in issues:
        print(issue)
    if issues:
        print("::error::Fix the spelling, or add a real word to cspell-words.txt.")
    return 1 if issues else 0


if __name__ == "__main__":
    sys.exit(main())
