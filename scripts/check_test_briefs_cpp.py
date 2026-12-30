#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reports C++ tests without a `/// @brief it should ...` comment above them.

The comment block right above a `TEST`, `TEST_F`, `TEST_P`, or `TYPED_TEST` holds a
`/// @brief` line whose text starts with "it should". The brief says the behavior the
test checks, so a failure reads as a broken promise.

    python3 scripts/check_test_briefs_cpp.py [paths...]

A path is relative to the working directory. A path with no test files fails.
"""

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TEST = re.compile(r"^(TEST|TEST_F|TEST_P|TYPED_TEST)\s*\(")
NAMES = re.compile(r"\(\s*(\w+)\s*,\s*(\w+)")
BRIEF = re.compile(r"^///\s*@brief\b\s*(.*)$")
SHOULD = re.compile(r"^it should\b")
SUFFIXES = ("_test.cpp", "_tests.cpp")
EXCLUDED = ("vendor/",)
MESSAGE = 'has no "/// @brief it should ..." comment above it.'


def check_text(text: str) -> list[tuple[int, str]]:
    """Returns the line and name of each test in text without an "it should" brief."""
    lines = text.splitlines()
    bad = []
    for i, line in enumerate(lines):
        if TEST.match(line) is None:
            continue
        # clang-format wraps a long test name onto the lines below the macro.
        match = NAMES.search(" ".join(lines[i : i + 4]))
        if match is None:
            continue
        j = i - 1
        while j >= 0 and lines[j].lstrip().startswith("//"):
            j -= 1
        block = [ln.strip() for ln in lines[j + 1 : i]]
        briefs = [m.group(1) for m in map(BRIEF.match, block) if m is not None]
        if not briefs or SHOULD.match(briefs[0]) is None:
            bad.append((i + 1, f"{match.group(1)}.{match.group(2)}"))
    return bad


def files(root: Path, paths: list[str]) -> list[str]:
    """Returns the tracked C++ test files under paths, relative to root."""
    out = subprocess.run(
        ["git", "ls-files", "--", *paths],
        cwd=root,
        capture_output=True,
        text=True,
        check=True,
    ).stdout.split()
    return [
        f
        for f in out
        if f.endswith(SUFFIXES) and not any(f.startswith(e) for e in EXCLUDED)
    ]


def check(root: Path, paths: list[str]) -> list[str]:
    """Returns a finding for each test under paths without an "it should" brief."""
    findings = []
    for f in files(root, paths):
        text = (root / f).read_text(encoding="utf-8", errors="replace")
        for line, name in check_text(text):
            findings.append(f"{f}:{line}: {name} {MESSAGE}")
    return findings


def main(argv: list[str], root: Path = ROOT, cwd: Path | None = None) -> int:
    base = cwd or Path.cwd()
    paths = []
    for arg in argv or [str(root)]:
        path = (base / arg).resolve()
        if not path.is_relative_to(root.resolve()):
            print(f"{arg} is outside the repository.", file=sys.stderr)
            return 2
        paths.append(str(path.relative_to(root.resolve())))
    empty = [p for p in paths if not files(root, [p])]
    if empty:
        print(f"No C++ test files under {' '.join(empty)}.", file=sys.stderr)
        return 2
    findings = check(root, paths)
    for finding in findings:
        print(finding)
    if findings:
        print(f"{len(findings)} tests without an it-should brief.", file=sys.stderr)
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
