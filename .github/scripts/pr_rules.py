#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Checks the shape of a pull request and fails with one line for each broken rule.

    python3 pr_rules.py <pr_number> [stack_window_seconds]

A pull request whose base is not main or a release branch is in a native GitHub
stack, or its parent is in the merge queue or on auto-merge: `gh stack link` refuses
such a parent, and GitHub moves the child to main when the parent merges. It has one
tier label, and review/human when it changes a schema. Its body has a ## Performance
section with text. The script reads the pull request through the API and never changes
it. `gh stack link` often comes just after the pull request opens or gets a new base,
and starts no run of this check. So a pull request in no stack is read again until
stack_window_seconds pass after it opened or last got a new base, whatever event
started the run, since a later event cancels the run of the first one.
Environment: GH_TOKEN, GITHUB_REPOSITORY.
"""

import json
import os
import re
import subprocess
import sys
import time
from dataclasses import dataclass
from datetime import datetime
from typing import Any

from classify import BOT, HUMAN

TIERS = {BOT, HUMAN}
STACK_POLL_SECONDS = 15
PERFORMANCE = "## Performance"
# Reviewers write these blocks into the body (review/render.py, Greptile).
REVIEWS = re.compile(
    r"<!-- (greptile|sedosaur)_comment -->.*?<!-- /\1_comment -->", re.DOTALL
)
HEADING = re.compile(r"^#{1,2}\s")
COMMENT = re.compile(r"<!--.*?-->", re.DOTALL)
# The REST API returns no stack, so the stack comes from GraphQL.
STACK_QUERY = """query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) { stack { id } }
  }
}"""
PARENT_QUERY = """query($owner: String!, $name: String!, $head: String!) {
  repository(owner: $owner, name: $name) {
    pullRequests(headRefName: $head, states: OPEN, first: 10) {
      nodes {
        number
        headRepositoryOwner { login }
        isInMergeQueue
        autoMergeRequest { enabledAt }
        stack { size }
        stackEntry { position }
      }
    }
  }
}"""


@dataclass(frozen=True)
class Parent:
    """The open pull request whose head is the base of a pull request."""

    number: int
    queued: bool
    """The parent is in the merge queue or on auto-merge."""
    stacked_child: bool
    """The native stack of the parent already has a pull request above it."""


def unstacked(pull: dict[str, Any]) -> bool:
    base = pull["base"]["ref"]
    return not (base == "main" or base.startswith("release/") or pull.get("stack"))


def stack_problem(pull: dict[str, Any], *, parent: Parent | None) -> str | None:
    if not unstacked(pull) or (parent and parent.queued):
        return None
    base = pull["base"]["ref"]
    start = (
        f"The base is `{base}`, not `main` or a `release/` branch, and the pull "
        "request is in no native stack."
    )
    if parent and parent.stacked_child:
        return (
            f"{start} The stack of #{parent.number} already has a pull request above "
            "it, and a native stack does not branch. Base this pull request on the top "
            f"of that stack, or on `main` after #{parent.number} merges."
        )
    number = pull["number"]
    link = f"gh stack link {parent.number} {number}" if parent else "gh stack link"
    return f"{start} Link it to its parent: `{link}`."


def stack_notice(pull: dict[str, Any], *, parent: Parent | None) -> str | None:
    if not unstacked(pull) or not parent or not parent.queued:
        return None
    return (
        f"The parent #{parent.number} is in the merge queue or on auto-merge, so "
        "`gh stack link` refuses it. GitHub moves the base of this pull request to "
        f"`main` when #{parent.number} merges."
    )


def human_files(files: list[str]) -> list[str]:
    """Returns the changed files that CONTRIBUTING.md always puts under review/human.
    The classifier judges client, CLI, config, and Console changes by their reports."""
    return [f for f in files if f.startswith("schemas/") and not f.endswith(".md")]


def tier_problem(labels: list[str], *, files: list[str]) -> str | None:
    tiers = sorted(label for label in labels if label.startswith("review/"))
    if not tiers:
        return (
            f"The pull request has no tier label. Add `{BOT}` or `{HUMAN}`: "
            "CONTRIBUTING.md, Review tiers, says which."
        )
    if len(tiers) > 1 or tiers[0] not in TIERS:
        found = ", ".join(f"`{t}`" for t in tiers)
        return f"Keep one tier label, `{BOT}` or `{HUMAN}`. Found: {found}."
    schema = human_files(files)
    if schema and tiers[0] != HUMAN:
        shown = ", ".join(f"`{f}`" for f in schema[:5])
        more = f" and {len(schema) - 5} more" if len(schema) > 5 else ""
        return (
            f"The pull request changes a schema ({shown}{more}), so it needs "
            f"`{HUMAN}`, not `{tiers[0]}`."
        )
    return None


def performance_text(body: str) -> str:
    """Returns the text of the ## Performance section without HTML comments. A line in
    a code block is never a heading."""
    lines = REVIEWS.sub("", body).splitlines()
    start = end = None
    fenced = False
    for i, line in enumerate(lines):
        if line.lstrip().startswith("```"):
            fenced = not fenced
        elif fenced:
            continue
        elif start is None and line.rstrip() == PERFORMANCE:
            start = i
        elif start is not None and HEADING.match(line):
            end = i
            break
    if start is None:
        return ""
    return COMMENT.sub("", "\n".join(lines[start + 1 : end])).strip()


def performance_problem(body: str | None) -> str | None:
    if performance_text(body or ""):
        return None
    return (
        f"The body needs a `{PERFORMANCE}` section with text: the measured cost, or "
        "why no runtime code path changes."
    )


def problems(
    pull: dict[str, Any], *, files: list[str], parent: Parent | None
) -> list[str]:
    found = [
        stack_problem(pull, parent=parent),
        tier_problem([label["name"] for label in pull["labels"]], files=files),
        performance_problem(pull.get("body")),
    ]
    return [p for p in found if p is not None]


def gh(*args: str) -> str:
    return subprocess.run(
        ["gh", *args], capture_output=True, text=True, check=True
    ).stdout


def graphql(repo: str, query: str, *fields: str) -> dict[str, Any]:
    owner, name = repo.split("/")
    out = gh(
        "api",
        "graphql",
        *("-f", f"query={query}", "-f", f"owner={owner}", "-f", f"name={name}"),
        *fields,
    )
    repository: dict[str, Any] = json.loads(out)["data"]["repository"]
    return repository


def read_pull(repo: str, number: int) -> dict[str, Any]:
    """Reads the pull request through REST, with its native stack from GraphQL."""
    pull: dict[str, Any] = json.loads(gh("api", f"repos/{repo}/pulls/{number}"))
    found = graphql(repo, STACK_QUERY, "-F", f"number={number}")
    pull["stack"] = found["pullRequest"]["stack"]
    return pull


def find_parent(repo: str, pull: dict[str, Any]) -> Parent | None:
    owner = repo.split("/", 1)[0]
    head = pull["base"]["ref"]
    found = graphql(repo, PARENT_QUERY, "-f", f"head={head}")["pullRequests"]
    nodes = [
        n
        for n in found["nodes"]
        if (n["headRepositoryOwner"] or {}).get("login") == owner
    ]
    if not nodes:
        return None
    node = nodes[0]
    stack, entry = node["stack"], node["stackEntry"]
    return Parent(
        number=node["number"],
        queued=node["isInMergeQueue"] or node["autoMergeRequest"] is not None,
        stacked_child=bool(stack and entry) and entry["position"] < stack["size"],
    )


def stack_deadline(
    pull: dict[str, Any], *, window: float, base_changes: list[str]
) -> float:
    """Returns the Unix time until which a pull request in no stack is read again."""
    times = [pull["created_at"], *base_changes]
    return max(datetime.fromisoformat(t).timestamp() for t in times) + window


def read_base_changes(repo: str, number: int) -> list[str]:
    return gh(
        "api",
        "--paginate",
        f"repos/{repo}/issues/{number}/timeline?per_page=100",
        "--jq",
        '.[] | select(.event == "base_ref_changed") | .created_at',
    ).split()


def main() -> None:
    number = int(sys.argv[1])
    window = float(sys.argv[2]) if len(sys.argv) > 2 else 0
    repo = os.environ["GITHUB_REPOSITORY"]
    pull = read_pull(repo, number)
    deadline = 0.0
    if unstacked(pull):
        changes = read_base_changes(repo, number)
        deadline = stack_deadline(pull, window=window, base_changes=changes)
    while unstacked(pull) and time.time() < deadline:
        time.sleep(STACK_POLL_SECONDS)
        pull = read_pull(repo, number)
    files = gh(
        "api",
        "--paginate",
        f"repos/{repo}/pulls/{number}/files?per_page=100",
        "--jq",
        ".[].filename",
    ).splitlines()
    parent = find_parent(repo, pull) if unstacked(pull) else None
    notice = stack_notice(pull, parent=parent)
    if notice:
        print(f"::notice::{notice}")
    found = problems(pull, files=files, parent=parent)
    for problem in found:
        print(f"::error::{problem}")
    if found:
        sys.exit(1)
    print(f"#{number} follows the pull request rules")


if __name__ == "__main__":
    main()
