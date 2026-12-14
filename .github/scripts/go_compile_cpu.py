#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Sums the compile CPU time in one or more Go action graphs, the JSON files that a Go
command such as `go list -debug-actiongraph=<file>` writes, and prints a Markdown
report.

The compile CPU of a package is the user plus system time of each build action of it.
A test variant of a package, such as `p [p.test]`, counts toward `p`. The report gives
the total of each file, the total of the packages under the prefix, and the packages
with the most compile CPU. An action that the build cache served has no time, so only
a build with an empty cache measures every package.

Usage: go_compile_cpu.py <graph>... [--prefix P] [--top N]
"""

import argparse
import json
import sys
from collections import Counter
from collections.abc import Iterable
from pathlib import Path
from typing import TypedDict

NS_PER_MINUTE = 60 * 10**9


class Action(TypedDict, total=False):
    """The fields of a Go action graph entry that the report reads."""

    Mode: str
    Package: str
    CmdUser: int
    CmdSys: int


def compile_ns(actions: Iterable[Action]) -> Counter[str]:
    """Returns the compile CPU of each package in nanoseconds."""
    totals: Counter[str] = Counter()
    for action in actions:
        if action.get("Mode") != "build":
            continue
        package = action.get("Package", "").split(" [", 1)[0]
        totals[package] += action.get("CmdUser", 0) + action.get("CmdSys", 0)
    return totals


def minutes(ns: int) -> str:
    return f"{ns / NS_PER_MINUTE:.1f}"


def report(graphs: dict[str, Counter[str]], prefix: str, top: int) -> str:
    total: Counter[str] = Counter()
    for packages in graphs.values():
        total.update(packages)
    lines = ["| Graph | Compile CPU (min) |", "| --- | ---: |"]
    lines += [f"| {name} | {minutes(sum(p.values()))} |" for name, p in graphs.items()]
    own = sum(ns for package, ns in total.items() if package.startswith(prefix))
    lines += [
        f"| All | {minutes(sum(total.values()))} |",
        f"| All, `{prefix}` only | {minutes(own)} |",
        "",
        "| Package | Compile CPU (min) |",
        "| --- | ---: |",
    ]
    lines += [f"| `{p}` | {minutes(ns)} |" for p, ns in total.most_common(top)]
    return "\n".join(lines) + "\n"


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("graphs", nargs="+", type=Path)
    parser.add_argument("--prefix", default="github.com/synnaxlabs/")
    parser.add_argument("--top", type=int, default=20)
    args = parser.parse_args(argv)
    graphs = {str(g): compile_ns(json.loads(g.read_text())) for g in args.graphs}
    sys.stdout.write(report(graphs, args.prefix, args.top))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
