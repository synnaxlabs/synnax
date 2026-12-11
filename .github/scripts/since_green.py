#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the filters of a pull request that its last green run did not pass.

python3 since_green.py <pull request> <base ref> <head repository> < filters.json
"""

import json
import os
import re
import subprocess
import sys
from collections.abc import Callable
from pathlib import Path, PurePosixPath
from typing import Any
from urllib.parse import quote

import yaml

Api = Callable[..., str]
Diff = Callable[[str, str], list[str]]

FILTERS = ".github/filters.yaml"
# The one folder a push can change and still reuse the last green run.
ROOT = "integration/"
# The checkout is the merge commit, whose second parent is the pull request head.
HEAD = "HEAD^2"
# Glob syntax past * and **, where full_match and paths-filter can disagree.
OTHER_GLOB = re.compile(r"[!?\[\]{}()|\\]")
# A last segment of !(stem)suffix: a name with the suffix whose stem is not the glob.
EXCLUDE = re.compile(r"(?P<dir>.*/)?!\((?P<stem>[^/]*)\)(?P<suffix>[^/]*)")
# The head of the newest record that a run of this repository left.
NEWEST = (
    "[.artifacts[] | select((.expired | not) and"
    " .workflow_run.head_repository_id == .workflow_run.repository_id)]"
    " | max_by(.created_at) | .workflow_run.head_sha // empty"
)


def patterns(value: Any) -> list[str]:
    """Flattens the nested path lists of a filter, which aliases make."""
    if isinstance(value, list):
        return [p for v in value for p in patterns(v)]
    return [str(value)]


def matches(path: str, pattern: str) -> bool:
    """Returns True if the change map pattern selects path, as paths-filter decides."""
    if m := EXCLUDE.fullmatch(pattern):
        head, stem, suffix = m["dir"] or "", m["stem"], m["suffix"]
        return matches(path, f"{head}*{suffix}") and not matches(
            PurePosixPath(path).name, f"{stem}{suffix}"
        )
    if OTHER_GLOB.search(pattern):
        raise ValueError(f"no rule to match {pattern!r}")
    return PurePosixPath(path).full_match(pattern)


def record(pr: str, base_ref: str) -> str:
    """Returns the name of the record that a green run of the pull request leaves."""
    # A ref cannot hold ~ and an artifact name cannot hold /.
    return f"green-{pr}-{base_ref.replace('/', '~')}"


def green_head(api: Api, repo: str, name: str) -> str:
    """Returns the head of the last green run that left the record, or no text."""
    url = f"repos/{repo}/actions/artifacts?name={quote(name, safe='')}&per_page=100"
    return api(url, "--jq", NEWEST).strip()


def changed(base: str, head: str) -> list[str]:
    """Returns the files changed between base and head. A rename lists both names."""
    subprocess.run(
        ["git", "fetch", "--no-tags", "--depth=1", "origin", base], check=True
    )
    return subprocess.run(
        ["git", "diff", "--name-only", "--no-renames", base, head],
        capture_output=True,
        text=True,
        check=True,
    ).stdout.splitlines()


def narrow(
    paths: dict[str, str], filters: dict[str, Any], files: list[str]
) -> dict[str, str]:
    """Returns the output of each filter, true when it was true and a file matches."""
    return {
        k: str(
            paths.get(k) == "true"
            and any(matches(f, p) for p in patterns(v) for f in files)
        ).lower()
        for k, v in filters.items()
    }


def outputs(
    api: Api,
    repo: str,
    name: str,
    paths: dict[str, str],
    filters: dict[str, Any],
    diff: Diff,
) -> tuple[dict[str, str], bool]:
    """Returns the output of each filter, and True if the green run narrowed them."""
    out = {k: paths.get(k, "false") for k in filters}
    if not name:
        return out, False
    try:
        head = green_head(api, repo, name)
        files = diff(head, HEAD) if head else []
        if files and all(f.startswith(ROOT) for f in files):
            narrowed = narrow(paths, filters, files)
            print(
                f"::notice::Only {ROOT} changed since the green run of {head[:10]},"
                " so the jobs that passed in that run do not run again.",
                file=sys.stderr,
            )
            return narrowed, True
    except (subprocess.CalledProcessError, OSError, ValueError) as e:
        print(f"::warning::Cannot read the last green run: {e}", file=sys.stderr)
    return out, False


def _gh_api(*args: str) -> str:
    return subprocess.run(
        [str(Path(__file__).parent / "gh_api.sh"), *args],
        check=True,
        stdout=subprocess.PIPE,
        text=True,
    ).stdout


def main(argv: list[str]) -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    pr, base_ref, head_repo = argv[1:4]
    # A fork runs fewer jobs, so its green run settles nothing.
    name = record(pr, base_ref) if pr and head_repo == repo else ""
    filters = yaml.safe_load(Path(FILTERS).read_text())
    out, reuse = outputs(_gh_api, repo, name, json.load(sys.stdin), filters, changed)
    for k, v in out.items():
        print(f"{k}={v}")
    print(f"green={name}")
    print(f"reuse={str(reuse).lower()}")


if __name__ == "__main__":
    main(sys.argv)
