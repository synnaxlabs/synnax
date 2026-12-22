#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the Bazel targets that clang-tidy must lint for a change, one per line.

    python3 cpp_lint_targets.py <base> <target pattern>...

It reads the files changed between base and HEAD and picks, among the C++ targets that
the patterns match, each target that lists a changed file in its sources or headers. A
changed BUILD.bazel picks every target of its package. The clang-tidy aspect lints each
header as its own file, so the target that owns a header reports the findings in it. A
finding that a header causes in an unchanged file that includes it shows only in
Nightly, which lints every target.

It prints the patterns as given, which is the full lint, when a lint input changed or
when no target owns a changed C++ file. It prints nothing when no target needs lint. The
reason goes to stderr.
"""

import json
import subprocess
import sys
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from pathlib import Path, PurePosixPath
from typing import Any

import git
from lint_inputs_moved import is_lint_input

# The file types that the clang-tidy aspect lints.
SUFFIXES = {
    *(".c", ".cc", ".cpp", ".cxx", ".c++", ".C"),
    *(".h", ".hh", ".hpp", ".hxx", ".inc", ".inl", ".H"),
}
# The version of Bazel and of each module set the toolchain and the third-party headers.
TOOLCHAIN = (".bazelversion", "MODULE.bazel.lock", "vendor/registry/")
# The workflow lints with the output of this script.
SELF = ".github/scripts/cpp_lint_targets.py"
# A wildcard build skips a manual target, and the aspect skips the other tag.
UNLINTED = {"manual", "no-clang-tidy"}


@dataclass
class Target:
    """A C++ target and the files it lists, as paths from the repository root."""

    label: str
    package: str
    files: set[str] = field(default_factory=set)
    # False for a target that the full lint skips too.
    linted: bool = True


def _path(label: str) -> str:
    package, _, name = label.removeprefix("//").partition(":")
    return f"{package}/{name}" if package else name


def parse(lines: Iterable[str]) -> list[Target]:
    """Returns the C++ targets in the streamed_jsonproto output of a Bazel query."""
    targets = []
    for line in lines:
        rule = json.loads(line).get("rule")
        if rule is None or not rule["ruleClass"].startswith("cc_"):
            continue
        attrs: dict[str, Any] = {
            a["name"]: a.get("stringListValue", []) for a in rule["attribute"]
        }
        label = rule["name"]
        targets.append(
            Target(
                label=label,
                package=label.removeprefix("//").partition(":")[0],
                files={
                    _path(source)
                    for name in ("srcs", "hdrs", "textual_hdrs")
                    for source in attrs.get(name, [])
                    if source.startswith("//")
                },
                linted=UNLINTED.isdisjoint(attrs.get("tags", [])),
            )
        )
    return targets


def query(patterns: list[str]) -> list[Target]:
    """Returns the C++ targets that the patterns match."""
    out = subprocess.run(
        ["bazel", "query", "--output=streamed_jsonproto", " + ".join(patterns)],
        stdout=subprocess.PIPE,
        text=True,
        check=True,
    ).stdout
    return parse(out.splitlines())


def is_input(path: str) -> bool:
    """Returns True if a change to path can change the findings in every file."""
    return (
        is_lint_input(path)
        or path == SELF
        or path.endswith(".bzl")
        or path.startswith(TOOLCHAIN)
    )


def _covers(patterns: list[str], path: str) -> bool:
    """Returns True if a /... pattern covers the directory of path."""
    return any(
        path.startswith(p.removeprefix("//").removesuffix("..."))
        for p in patterns
        if p.endswith("/...")
    )


def _names(patterns: list[str], path: str) -> bool:
    """Returns True if a pattern names a target in the directory of path."""
    parent = str(PurePosixPath(path).parent)
    return any(
        p.removeprefix("//").partition(":")[0] == parent
        for p in patterns
        if not p.endswith("/...")
    )


def _log(message: str) -> None:
    print(message, file=sys.stderr)


def select(
    changed: Iterable[str],
    patterns: list[str],
    targets: Callable[[list[str]], list[Target]] = query,
    exists: Callable[[str], bool] = lambda p: Path(p).is_file(),
) -> list[str]:
    """Returns the targets to lint for the changed paths: the patterns for a full lint,
    or an empty list when nothing needs lint."""
    paths = sorted(set(changed))
    inputs = [p for p in paths if is_input(p)]
    if inputs:
        _log(f"Full lint: {', '.join(inputs)} can change every finding.")
        return patterns
    # A deleted file has no finding. Its BUILD.bazel changes too if it listed the file.
    files = [
        p for p in paths if (_covers(patterns, p) or _names(patterns, p)) and exists(p)
    ]
    packages = {
        str(PurePosixPath(p).parent)
        for p in files
        if PurePosixPath(p).name == "BUILD.bazel"
    }
    sources = [p for p in files if PurePosixPath(p).suffix in SUFFIXES]
    if not packages and not sources:
        _log("Nothing to lint: the change has no C++ or BUILD.bazel file here.")
        return []
    known = targets(patterns)
    owned = {f for t in known for f in t.files}
    # The other targets of a package that a pattern names in part can own a file there.
    orphans = [p for p in sources if p not in owned and _covers(patterns, p)]
    if orphans:
        _log(
            f"::warning::Full lint: no C++ target owns {', '.join(orphans)}. Add each "
            "file to a target, or clang-tidy never reads it."
        )
        return patterns
    picked = [t for t in known if t.package in packages or t.files & set(sources)]
    for target in picked:
        if not target.linted:
            _log(f"Skipped {target.label}: its tags keep it out of every lint.")
    labels = sorted(t.label for t in picked if t.linted)
    if not labels:
        _log("Nothing to lint: no linted target owns a changed file.")
    return labels


def main(argv: list[str]) -> None:
    base, *patterns = argv[1:]
    for target in select(git.changed(base, "HEAD"), patterns):
        print(target)


if __name__ == "__main__":
    main(sys.argv)
