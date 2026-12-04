#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Selects the agent-ready Linear issues an agent can start now.

An issue is ready when it is in Backlog or Todo, every blocker is Done, no open pull
request names it, and its project has fewer than the cap in flight. In flight means In
Progress or In Review, or named by an open pull request in any state. Its `## Agent`
section names an RFC and a Phase, or the Cause of a bug that the weekly recording triage
filed. The triage never adds the agent-ready label: a person adds it after checking that
the title and the cause hold no customer data. Only a bug may have no project; the
issues with no project share one cap. Without --dry-run, moves each selected issue to In
Progress and writes the agent workflow matrix to --output.

Needs LINEAR_CLIENT_ID and LINEAR_CLIENT_SECRET for a Linear OAuth app with client
credentials on, and gh authenticated for the repository. Linear shows its changes as the
app.

Usage: dispatch_agents.py [--dry-run] [--cap N] [--output FILE]
"""

import argparse
import json
import re
import subprocess
import sys
from collections import Counter
from dataclasses import dataclass
from typing import Any

from linear_app import LABEL, TEAM, linear, linear_token, post

STARTED_STATE = "In Progress"
_KEY = re.compile(r"\bSY-(\d+)\b", re.IGNORECASE)
_FIELD = re.compile(r"^[-*]?\s*(RFC|Phase|Cause):\s*`?([^`\s]+)`?\s*$", re.MULTILINE)

ISSUES_QUERY = """
query($after: String, $team: String!, $label: String!, $numbers: [Float!]!) {
  issues(first: 100, after: $after, filter: {
    team: {key: {eq: $team}},
    labels: {some: {name: {eq: $label}}},
    or: [
      {state: {type: {in: ["backlog", "unstarted", "started"]}}},
      {number: {in: $numbers}}
    ]
  }) {
    nodes {
      id identifier number title description
      state { type }
      project { name }
      inverseRelations(first: 250) {
        nodes { type issue { identifier state { type } } }
        pageInfo { hasNextPage }
      }
    }
    pageInfo { hasNextPage endCursor }
  }
}
"""

PHASE_PROMPT = """Implement Linear issue {key}: {title}

This is phase {phase} of the RFC at `{rfc}`. Read the RFC and the AGENTS.md files
before you write code. Do only this phase, as one pull request into `main` that merges
on its own. Title it `{key}: {title}` and fill `.github/pull_request_template.md`. If
the phase cannot land as the RFC plans it, stop and explain why. Do not change the
plan."""

BUG_PROMPT = """Fix Linear issue {key}: {title}

The cause is at `{cause}`. Read the AGENTS.md files before you write code. Open one pull
request into `main`, with a spec that fails before the fix and passes after it. Title it
`{key}: {title}` and fill `.github/pull_request_template.md`. The bug comes from private
user session recordings. In code, commits, and the pull request, never write a recording
link, a PostHog ID, a detail of a recording, or the name of a person, a company, or
anything a user typed. If the cause is not at `{cause}` or the fix is not small, stop
and explain why."""


@dataclass(frozen=True, kw_only=True)
class Issue:
    id: str
    key: str
    number: int
    title: str
    description: str
    state: str
    project: str | None
    # None when the issue has more relations than one page holds.
    blocker_states: tuple[str, ...] | None


@dataclass(frozen=True, kw_only=True)
class Dispatch:
    issue: Issue
    # What the agent starts from: an RFC phase or the cause of a bug.
    source: str
    prompt: str

    def matrix_entry(self) -> dict[str, str]:
        key, title = self.issue.key, self.issue.title
        return {"issue": key, "title": f"{key}: {title}", "prompt": self.prompt}


def parse_issue(node: dict[str, Any]) -> Issue:
    """Converts one Linear GraphQL issue node into an Issue."""
    relations = node["inverseRelations"]
    blockers = (
        None
        if relations["pageInfo"]["hasNextPage"]
        else tuple(
            r["issue"]["state"]["type"]
            for r in relations["nodes"]
            if r["type"] == "blocks"
        )
    )
    return Issue(
        id=node["id"],
        key=node["identifier"],
        number=node["number"],
        title=node["title"],
        description=node["description"] or "",
        state=node["state"]["type"],
        project=(node["project"] or {}).get("name"),
        blocker_states=blockers,
    )


def open_pr_keys(prs: list[dict[str, str]]) -> set[str]:
    """Returns the SY-#### keys named in the titles or branches of open PRs."""
    return {
        f"SY-{m.group(1)}"
        for pr in prs
        for text in (pr["title"], pr["headRefName"])
        for m in _KEY.finditer(text)
    }


def agent_fields(description: str) -> dict[str, str]:
    """Returns the RFC, Phase, and Cause items of the `## Agent` section, if any."""
    sections = re.split(r"^## ", description, flags=re.MULTILINE)
    agent = next((s for s in sections if s.split("\n", 1)[0].strip() == "Agent"), "")
    return dict(_FIELD.findall(agent))


def dispatch(issue: Issue, fields: dict[str, str]) -> Dispatch:
    """Returns the dispatch of an issue whose fields name an RFC phase or a cause."""
    key, title = issue.key, issue.title
    if {"RFC", "Phase"} <= fields.keys():
        rfc, phase = fields["RFC"], fields["Phase"]
        prompt = PHASE_PROMPT.format(key=key, title=title, phase=phase, rfc=rfc)
        return Dispatch(issue=issue, source=f"{rfc} phase {phase}", prompt=prompt)
    cause = fields["Cause"]
    prompt = BUG_PROMPT.format(key=key, title=title, cause=cause)
    return Dispatch(issue=issue, source=f"cause {cause}", prompt=prompt)


def select(
    issues: list[Issue], *, open_prs: set[str], cap: int
) -> tuple[list[Dispatch], list[str]]:
    """Returns the issues to dispatch, oldest first, and a reason for each skip."""
    in_flight = Counter(
        i.project for i in issues if i.state == "started" or i.key in open_prs
    )
    dispatches: list[Dispatch] = []
    skipped: list[str] = []
    for issue in sorted(issues, key=lambda i: i.number):
        if issue.state not in ("backlog", "unstarted") or issue.key in open_prs:
            continue
        fields = agent_fields(issue.description)
        phase = {"RFC", "Phase"} <= fields.keys()
        bug = not phase and "Cause" in fields
        if issue.project is None and not bug:
            skipped.append(f"{issue.key}: no project")
        elif issue.blocker_states is None:
            skipped.append(f"{issue.key}: too many relations to check its blockers")
        elif any(s != "completed" for s in issue.blocker_states):
            skipped.append(f"{issue.key}: blocked")
        elif not phase and not bug:
            skipped.append(f"{issue.key}: no RFC and Phase under ## Agent")
        elif in_flight[issue.project] >= cap:
            group = issue.project or "no project"
            skipped.append(f"{issue.key}: {group} has {cap} in flight")
        else:
            in_flight[issue.project] += 1
            dispatches.append(dispatch(issue, fields))
    return dispatches, skipped


def fetch_issues(token: str, *, open_prs: set[str]) -> list[Issue]:
    """Returns the open agent-ready issues, plus those in any state that an open PR
    names, so they count toward their project's cap."""
    numbers = sorted(int(key.removeprefix("SY-")) for key in open_prs)
    issues: list[Issue] = []
    after: str | None = None
    while True:
        variables = {"after": after, "team": TEAM, "label": LABEL, "numbers": numbers}
        page = linear(post, token, ISSUES_QUERY, variables)["issues"]
        issues.extend(parse_issue(n) for n in page["nodes"])
        if not page["pageInfo"]["hasNextPage"]:
            return issues
        after = page["pageInfo"]["endCursor"]


def fetch_open_prs() -> list[dict[str, str]]:
    out = subprocess.run(
        [
            *("gh", "pr", "list", "--state", "open", "--limit", "1000"),
            *("--json", "title,headRefName"),
        ],
        check=True,
        capture_output=True,
        text=True,
    ).stdout
    prs: list[dict[str, str]] = json.loads(out)
    return prs


def start(token: str, *, issues: list[Issue]) -> tuple[list[Issue], list[str]]:
    """Moves each issue to In Progress. Returns the moved issues and an error for
    each issue that did not move, so the moved ones still get their agents."""
    states = linear(
        post,
        token,
        "query($team: String!) { teams(filter: {key: {eq: $team}}) "
        "{ nodes { states { nodes { id name } } } } }",
        {"team": TEAM},
    )["teams"]["nodes"][0]["states"]["nodes"]
    state_id = next(s["id"] for s in states if s["name"] == STARTED_STATE)
    moved: list[Issue] = []
    errors: list[str] = []
    for issue in issues:
        try:
            result = linear(
                post,
                token,
                "mutation($id: String!, $state: String!) "
                "{ issueUpdate(id: $id, input: {stateId: $state}) { success } }",
                {"id": issue.id, "state": state_id},
            )
        except (OSError, RuntimeError) as e:
            errors.append(f"{issue.key}: {e}")
            continue
        if result["issueUpdate"]["success"]:
            moved.append(issue)
        else:
            errors.append(f"{issue.key}: Linear did not apply the update")
    return moved, errors


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--cap", type=int, default=3)
    parser.add_argument("--output")
    args = parser.parse_args()
    open_prs = open_pr_keys(fetch_open_prs())
    with linear_token() as token:
        dispatches, skipped = select(
            fetch_issues(token, open_prs=open_prs), open_prs=open_prs, cap=args.cap
        )
        for reason in skipped:
            print(f"skip {reason}", file=sys.stderr)
        for d in dispatches:
            verb = "would dispatch" if args.dry_run else "dispatch"
            print(f"{verb} {d.issue.key}: {d.issue.title} ({d.source})")
        if args.dry_run:
            return
        moved, errors = start(token, issues=[d.issue for d in dispatches])
        started = [d for d in dispatches if d.issue in moved]
        if args.output:
            matrix = {"include": [d.matrix_entry() for d in started]}
            with open(args.output, "a") as f:
                f.write(f"count={len(started)}\nmatrix={json.dumps(matrix)}\n")
        if errors:
            sys.exit("failed to move to In Progress:\n" + "\n".join(errors))


if __name__ == "__main__":
    main()
