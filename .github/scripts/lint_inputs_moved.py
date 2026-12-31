#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints whether a Go and a C++ lint input changed on main after a merge group's pull
request branched from it, as go=<bool> and cpp=<bool> lines.

    python3 lint_inputs_moved.py <head_ref> <base_sha> <first_parent>

head_ref is the merge group branch, which names the pull request. The script finds the
merge base of base_sha and the pull request head, and prints true for a language when a
file between that merge base and first_parent is one of its lint inputs, else false. The
pull request ran lint against the inputs at its merge base, so the merge queue lints a
language again only when its inputs moved. Any failure prints true for both, so the
queue lints when it cannot tell.
"""

import os
import re
import subprocess
import sys
from collections.abc import Callable
from pathlib import PurePosixPath
from typing import NamedTuple

import gh
import git

Api = Callable[..., str]


class Inputs(NamedTuple):
    """The files that can change what the lint of one language reports."""

    # File names that count in every directory.
    names: tuple[str, ...]
    paths: tuple[str, ...]
    dirs: tuple[str, ...] = ()

    def match(self, path: str) -> bool:
        return (
            PurePosixPath(path).name in self.names
            or path in self.paths
            or path.startswith(self.dirs)
        )


INPUTS = {
    # go.mod sets the Go version. The directories hold the custom golangci-lint
    # analyzers and the check for Ginkgo specs without a suite.
    "go": Inputs(
        names=(".golangci.yaml", ".golangci.yml", ".custom-gcl.yaml", "go.mod"),
        paths=(".github/workflows/test.go.yaml",),
        dirs=("x/go/analyzers/", "x/go/ginkgosuite/", "x/go/cmd/ginkgosuite/"),
    ),
    # The Bazel files pin clang-tidy and configure how it runs. vendor/ and patches/
    # hold the third-party code, its submodules, and its patches, which every file can
    # include. The scripts choose the targets to lint.
    "cpp": Inputs(
        names=(".clang-tidy",),
        paths=(
            ".github/scripts/cpp_lint_targets.py",
            ".github/scripts/git.py",
            ".github/scripts/lint_inputs_moved.py",
            ".github/workflows/test.cpp.yaml",
            ".bazelignore",
            ".bazelrc",
            ".bazelversion",
            ".gitmodules",
            "BUILD.bazel",
            "MODULE.bazel",
            "MODULE.bazel.lock",
            "scripts/clang_tidy_wrapper.sh",
        ),
        dirs=("patches/", "vendor/"),
    ),
}

HEAD_REF = re.compile(r"/pr-(\d+)-[0-9a-f]+$")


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


def moved(
    api: Api,
    repo: str,
    head_ref: str,
    base_sha: str,
    first_parent: str,
    diff: Callable[[str, str], list[str]] = git.changed,
) -> dict[str, bool]:
    """Returns whether a lint input of each language changed after the pull request
    branched. Every language is True if that cannot be found."""
    try:
        base = merge_base(api, repo, pr_number(head_ref), base_sha)
        paths = diff(base, first_parent)
    except (subprocess.CalledProcessError, OSError, ValueError) as e:
        print(f"::warning::Cannot find the moved lint inputs: {e}", file=sys.stderr)
        return dict.fromkeys(INPUTS, True)
    return {lang: any(map(i.match, paths)) for lang, i in INPUTS.items()}


def main(argv: list[str]) -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    for lang, value in moved(gh.api, repo, argv[1], argv[2], argv[3]).items():
        print(f"{lang}={str(value).lower()}")


if __name__ == "__main__":
    main(sys.argv)
