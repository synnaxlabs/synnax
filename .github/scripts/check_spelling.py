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
the change. This script lints each file that differs between <base> and HEAD, and keeps
the issues on added lines. It prints them, and exits with status 1 when there are any.
"""

import re
import subprocess
import sys
from collections.abc import Callable, Iterable

HUNK = re.compile(r"^@@ -\S+ \+(\d+)(?:,(\d+))? @@")
ISSUE = re.compile(r"^(.+?):(\d+):\d+ - ")

Lint = Callable[[list[str]], subprocess.CompletedProcess[str]]


def added_lines(base: str, path: str) -> set[int]:
    """Returns the numbers of the lines of path in HEAD that base does not have."""
    diff = subprocess.run(
        ["git", "diff", "--unified=0", "--no-color", "--no-ext-diff"]
        + [base, "HEAD", "--", path],
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        check=True,
    ).stdout
    lines: set[int] = set()
    for line in diff.splitlines():
        if match := HUNK.match(line):
            start = int(match[1])
            lines.update(range(start, start + int(match[2] or 1)))
    return lines


def changed_files(base: str) -> list[str]:
    """Returns the files of HEAD that differ from base."""
    out = subprocess.run(
        ["git", "diff", "--name-only", "--no-renames", "--diff-filter=d", "-z"]
        + [base, "HEAD"],
        capture_output=True,
        text=True,
        check=True,
    ).stdout
    return [path for path in out.split("\0") if path]


def cspell(paths: list[str]) -> subprocess.CompletedProcess[str]:
    """Lints paths with the CSpell of the workspace."""
    return subprocess.run(
        ["pnpm", "--silent", "check-spelling", "--no-color", "--file-list", "stdin"],
        input="\n".join(paths),
        stdout=subprocess.PIPE,
        text=True,
    )


def new_issues(base: str, output: Iterable[str]) -> list[str]:
    """Returns the lines of a CSpell report that are on lines added since base."""
    added: dict[str, set[int]] = {}
    issues = []
    for line in output:
        if not (match := ISSUE.match(line)):
            continue
        path = match[1]
        if path not in added:
            added[path] = added_lines(base, path)
        if int(match[2]) in added[path]:
            issues.append(line)
    return issues


def check(base: str, lint: Lint = cspell) -> list[str]:
    """Returns the spelling issues on the lines added since base."""
    paths = changed_files(base)
    if not paths:
        return []
    result = lint(paths)
    output = result.stdout.splitlines()
    # CSpell also exits with 1 when it cannot run, and then it reports no issue.
    if result.returncode != 0 and not any(ISSUE.match(line) for line in output):
        raise RuntimeError(f"cspell exited with status {result.returncode}")
    return new_issues(base, output)


def main() -> int:
    issues = check(sys.argv[1])
    for issue in issues:
        print(issue)
    if issues:
        print("::error::Fix the spelling, or add a real word to cspell-words.txt.")
    return 1 if issues else 0


if __name__ == "__main__":
    sys.exit(main())
