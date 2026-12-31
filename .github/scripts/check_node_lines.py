#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Checks the Node.js lines of the published TypeScript packages against the Node.js
release schedule.

Usage: check_node_lines.py

It fails when the engines range of a published package allows an LTS line past its end
of life, or when an LTS line is in support and CI does not test it.
"""

import json
import re
import sys
import urllib.request
from collections.abc import Callable
from datetime import UTC, date, datetime
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
PUBLISHED = ("alamos/ts", "client/ts", "freighter/ts", "x/ts")
SCHEDULE = "https://raw.githubusercontent.com/nodejs/Release/main/schedule.json"
# The Node.js versions that the TypeScript tests add when node_lts is set. An empty
# version is the one in devEngines.
TESTED = re.compile(r"inputs\.node_lts\s*&&\s*'(\[[^']*\])'")
COMPARATOR = re.compile(r"(\^|~|>=|<=|>|<|=)?v?(\d+)(?:\.(\d+))?(?:\.(\d+))?")

Schedule = dict[str, dict[str, str]]


def allows(engines: str, line: int) -> bool:
    """Returns whether any version of a Node.js line satisfies a semver range."""
    for group in engines.split("||"):
        comparators = group.split()
        if not comparators:
            raise ValueError(f"'{engines}' has an empty range.")
        if all(_allows(c, line) for c in comparators):
            return True
    return False


def _allows(comparator: str, line: int) -> bool:
    match = COMPARATOR.fullmatch(comparator)
    if match is None:
        raise ValueError(f"'{comparator}' is not a range this check reads.")
    operator, major = match[1] or "=", int(match[2])
    whole = match[3] in (None, "0") and match[4] in (None, "0")
    match operator:
        case "^" | "~" | "=":
            return line == major
        case ">=":
            return line >= major
        case ">":
            return line > major or (line == major and match[3] is not None)
        case "<=":
            return line <= major
        case _:
            return line < major or (line == major and not whole)


def lts_lines(schedule: Schedule) -> dict[int, dict[str, date]]:
    """Returns the dates of each LTS line in the schedule, by major version."""
    lines = {}
    for name, dates in schedule.items():
        major = re.fullmatch(r"v(\d+)", name)
        if major is not None and "lts" in dates:
            lines[int(major[1])] = {
                key: date.fromisoformat(dates[key]) for key in ("lts", "end")
            }
    return lines


def ci_lines(workflow: str, dev_engines: str) -> set[int]:
    """Returns the Node.js lines that the TypeScript tests run on."""
    match = TESTED.search(workflow)
    if match is None:
        raise ValueError("test.ts.yaml lists no Node.js LTS versions.")
    versions = [v or dev_engines for v in json.loads(match[1])]
    return {int(v.split(".")[0]) for v in versions}


def check(
    schedule: Schedule, engines: dict[str, str], tested: set[int], today: date
) -> list[str]:
    """Returns a message for each problem, or none."""
    problems = []
    for line, dates in sorted(lts_lines(schedule).items()):
        if dates["end"] < today:
            for package, range_ in sorted(engines.items()):
                if allows(range_, line):
                    problems.append(
                        f"{package} allows Node.js {line} ('{range_}'), which reached "
                        f"its end of life on {dates['end']}. Raise the engines floor."
                    )
        elif dates["lts"] <= today and line not in tested:
            problems.append(
                f"Node.js {line} is an LTS line since {dates['lts']}, and CI does not "
                "test it. Add it to the node matrix of test.ts.yaml."
            )
    return problems


def _fetch() -> Any:
    with urllib.request.urlopen(SCHEDULE, timeout=30) as response:
        return json.load(response)


def main(
    root: Path = ROOT,
    fetch: Callable[[], Any] = _fetch,
    today: date | None = None,
) -> int:
    engines = {
        package: json.loads((root / package / "package.json").read_text())["engines"][
            "node"
        ]
        for package in PUBLISHED
    }
    dev_engines = json.loads((root / "package.json").read_text())["devEngines"]
    workflow = (root / ".github" / "workflows" / "test.ts.yaml").read_text()
    tested = ci_lines(workflow, dev_engines["runtime"]["version"])
    problems = check(fetch(), engines, tested, today or datetime.now(UTC).date())
    for problem in problems:
        print(f"::error::{problem}", file=sys.stderr)
    if not problems:
        print(f"Each LTS line is supported and tested: CI tests {sorted(tested)}.")
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
