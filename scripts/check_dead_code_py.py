#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reports dead Python code that `vulture` finds with high confidence.

Runs the pinned `vulture` over the uv workspace members. Fails on a finding that the
baseline does not list, and on a listed finding that is gone. Lines do not count, so an
edit that moves a finding does not fail. `--write` sets the baseline to the current
findings.

    uv run --project scripts scripts/check_dead_code_py.py [--write]
"""

import argparse
import json
import re
import subprocess
import sys
import tomllib
from collections import Counter
from dataclasses import dataclass
from pathlib import Path

VULTURE = "vulture@2.16"
MIN_CONFIDENCE = 80
BASELINE = ".github/dead-code-py.json"
EXCLUDE = "*/.venv/*,*/node_modules/*,*/build/*"
ROOT = Path(__file__).resolve().parents[1]
LINE = re.compile(r"^(?P<path>.+?):(?P<line>\d+): (?P<message>.+) \(\d+% confidence")


@dataclass(frozen=True, kw_only=True, order=True)
class Finding:
    path: str
    line: int
    message: str

    def __str__(self) -> str:
        return f"{self.path}:{self.line}: {self.message}"


def roots(root: Path) -> list[str]:
    """Returns the workspace members that no other member holds."""
    pyproject = tomllib.loads((root / "pyproject.toml").read_text())
    members = sorted(pyproject["tool"]["uv"]["workspace"]["members"])
    return [m for m in members if not any(m.startswith(f"{o}/") for o in members)]


def parse(output: str) -> list[Finding]:
    """Returns the findings in the output of `vulture`."""
    found = []
    for line in output.splitlines():
        match = LINE.match(line)
        if match is None:
            raise ValueError(f"unexpected vulture output: {line}")
        found.append(
            Finding(
                path=Path(match["path"]).as_posix(),
                line=int(match["line"]),
                message=match["message"],
            )
        )
    return sorted(found)


def compare(
    found: list[Finding], baseline: dict[str, list[str]]
) -> tuple[list[Finding], list[str]]:
    """Returns the findings beyond what the baseline lists, and the baseline entries
    that are gone."""
    listed = Counter((p, m) for p, messages in baseline.items() for m in messages)
    new = []
    for f in found:
        if listed[(f.path, f.message)] > 0:
            listed[(f.path, f.message)] -= 1
        else:
            new.append(f)
    stale = [f"{p}: {m}" for (p, m), n in sorted(listed.items()) for _ in range(n)]
    return new, stale


def to_baseline(found: list[Finding]) -> dict[str, list[str]]:
    baseline: dict[str, list[str]] = {}
    for f in found:
        baseline.setdefault(f.path, []).append(f.message)
    return {p: sorted(messages) for p, messages in sorted(baseline.items())}


def main(argv: list[str] | None = None, *, root: Path = ROOT) -> None:
    """Runs the check in the repository at root. Exits with 1 when it fails."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument(
        "--write", action="store_true", help="set the baseline to the findings"
    )
    args = parser.parse_args(argv)
    result = subprocess.run(
        [
            "uvx",
            VULTURE,
            *roots(root),
            "--min-confidence",
            str(MIN_CONFIDENCE),
            "--exclude",
            EXCLUDE,
        ],
        cwd=root,
        capture_output=True,
        text=True,
    )
    # vulture exits with 3 when it finds dead code.
    if result.returncode not in (0, 3):
        sys.exit(result.stderr)
    found = parse(result.stdout)
    path = root / BASELINE
    if args.write:
        path.write_text(json.dumps(to_baseline(found), indent=2) + "\n")
        print(f"Wrote {len(found)} findings to {BASELINE}")
        return
    new, stale = compare(found, json.loads(path.read_text()))
    for f in new:
        print(f)
    for s in stale:
        print(f"{BASELINE}: {s} is gone; remove it")
    if new or stale:
        print(
            f"{len(new)} new findings, {len(stale)} stale baseline entries. Remove the "
            "new dead code. After you remove listed code, run with --write.",
            file=sys.stderr,
        )
        sys.exit(1)


if __name__ == "__main__":
    main()
