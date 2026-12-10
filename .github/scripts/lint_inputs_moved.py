#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints whether a lint input changed on main after a merge group's pull request
branched from it.

    python3 lint_inputs_moved.py <head_ref> <base_sha> <first_parent>

head_ref is the merge group branch, which names the pull request. The script finds the
merge base of base_sha and the pull request head, and prints true when a file between
that merge base and first_parent is a lint input, else false. The pull request ran lint
against the inputs at its merge base, so the merge queue lints again only when they
moved. Any failure prints true, so the queue lints when it cannot tell.
"""

import os
import re
import subprocess
import sys
from collections.abc import Callable
from pathlib import Path, PurePosixPath

Api = Callable[..., str]

# Files that set lint rules wherever they are. go.mod sets the Go version.
NAMES = (".golangci.yaml", ".golangci.yml", ".custom-gcl.yaml", ".clang-tidy", "go.mod")
# Files that pin the Go, golangci-lint, and clang-tidy versions, or configure the lint
# runs.
PATHS = (
    ".github/workflows/test.go.yaml",
    ".github/workflows/test.cpp.yaml",
    ".bazelrc",
    "BUILD.bazel",
    "MODULE.bazel",
    "scripts/clang_tidy_wrapper.sh",
)
# The custom golangci-lint analyzers and the check for Ginkgo specs without a suite.
DIRS = ("x/go/analyzers/", "x/go/ginkgosuite/", "x/go/cmd/ginkgosuite/")

HEAD_REF = re.compile(r"/pr-(\d+)-[0-9a-f]+$")


def is_lint_input(path: str) -> bool:
    """Returns True if a change to path can change what lint reports."""
    return PurePosixPath(path).name in NAMES or path in PATHS or path.startswith(DIRS)


def pr_number(head_ref: str) -> int:
    """Returns the pull request number in a merge group branch name."""
    match = HEAD_REF.search(head_ref)
    if match is None:
        raise ValueError(f"no pull request in {head_ref!r}")
    return int(match.group(1))


def merge_base(api: Api, repo: str, pr: int, base_sha: str) -> str:
    """Returns the merge base of base_sha and the head of the pull request."""
    head = api(f"repos/{repo}/pulls/{pr}", "--jq", ".head.sha").strip()
    sha = api(
        f"repos/{repo}/compare/{base_sha}...{head}?per_page=1",
        "--jq",
        ".merge_base_commit.sha",
    ).strip()
    if not sha:
        raise ValueError(f"no merge base for {base_sha} and {head}")
    return sha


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


def moved(
    api: Api,
    repo: str,
    head_ref: str,
    base_sha: str,
    first_parent: str,
    diff: Callable[[str, str], list[str]] = changed,
) -> bool:
    """Returns True if a lint input changed after the pull request branched, or if
    that cannot be found."""
    try:
        base = merge_base(api, repo, pr_number(head_ref), base_sha)
        return any(is_lint_input(p) for p in diff(base, first_parent))
    except (subprocess.CalledProcessError, OSError, ValueError) as e:
        print(f"::warning::Cannot find the moved lint inputs: {e}", file=sys.stderr)
        return True


def _gh_api(*args: str) -> str:
    return subprocess.run(
        [str(Path(__file__).parent / "gh_api.sh"), *args],
        check=True,
        stdout=subprocess.PIPE,
        text=True,
    ).stdout


def main(argv: list[str]) -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    print(str(moved(_gh_api, repo, argv[1], argv[2], argv[3])).lower())


if __name__ == "__main__":
    main(sys.argv)
