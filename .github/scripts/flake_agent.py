#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Starts one agent for each `flake` issue that the CI failure sweep filed or
commented on.

    python3 flake_agent.py dispatch <issues.json> --ref <branch>
    python3 flake_agent.py gate <issue> --run-url <url> [--output <file>]

dispatch starts Agent - Flake one time for each issue in the issues.json of a sweep.
gate decides in that workflow whether an agent may start on the issue. It may when the
issue is open with the `flake` label, no open pull request names it, and no agent
started on it in the last WINDOW. Then gate comments the MARKER on the issue, which
starts that window, and writes the prompt to --output. It prints "run" or
"skip <reason>". Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import argparse
import json
import os
import subprocess
import sys
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import gh

WORKFLOW = "agent.flake.yaml"
LABEL = "flake"
MARKER = "<!-- agent:flake -->"
# The login of GITHUB_TOKEN, which posts the marker.
ACTIONS = "github-actions[bot]"
WINDOW = timedelta(hours=24)
PROMPT = Path(__file__).resolve().parents[1] / "agents" / "flake.md"

Api = Callable[..., str]


def issue_numbers(touched: list[dict[str, Any]]) -> list[int]:
    """Returns each issue of the sweep one time. A dry run files issue 0."""
    return sorted({t["number"] for t in touched if t["number"] > 0})


def dispatch(write: Api, repo: str, ref: str, numbers: list[int]) -> list[str]:
    """Starts Agent - Flake for each issue and returns an error for each that did not
    start, so one failed request does not stop the others."""
    errors = []
    for number in numbers:
        try:
            write(
                f"repos/{repo}/actions/workflows/{WORKFLOW}/dispatches",
                *("-X", "POST", "-f", f"ref={ref}", "-f", f"inputs[issue]={number}"),
            )
        except subprocess.CalledProcessError as e:
            errors.append(f"#{number}: {e}")
    return errors


def _time(text: str) -> datetime:
    return datetime.fromisoformat(text)


def open_prs(timeline: list[dict[str, Any]]) -> list[int]:
    """Returns the open pull requests that name the issue."""
    prs = set()
    for event in timeline:
        if event.get("event") != "cross-referenced":
            continue
        source = (event.get("source") or {}).get("issue") or {}
        if source.get("pull_request") and source.get("state") == "open":
            prs.add(source["number"])
    return sorted(prs)


def last_start(timeline: list[dict[str, Any]]) -> datetime | None:
    """Returns when the newest agent started on the issue, or None."""
    starts = [
        _time(e["created_at"])
        for e in timeline
        if e.get("event") == "commented"
        and (e.get("user") or {}).get("login") == ACTIONS
        and MARKER in (e.get("body") or "")
    ]
    return max(starts, default=None)


def skip(issue: dict[str, Any], timeline: list[dict[str, Any]], now: datetime) -> str:
    """Returns why no agent may start on the issue, or an empty string."""
    if issue.get("pull_request"):
        return "it is a pull request"
    if issue["state"] != "open":
        return "the issue is closed"
    if LABEL not in {label["name"] for label in issue["labels"]}:
        return f"the issue has no {LABEL} label"
    prs = open_prs(timeline)
    if prs:
        return "open pull request " + ", ".join(f"#{n}" for n in prs) + " names it"
    started = last_start(timeline)
    if started and now - started < WINDOW:
        hours = int(WINDOW.total_seconds() // 3600)
        return (
            f"an agent started on it at {started:%F %R} UTC, in the last {hours} hours"
        )
    return ""


def prompt(number: int, title: str) -> str:
    return f"{PROMPT.read_text()}\nThe issue is #{number}: {title}\n"


def gate(
    api: Api, write: Api, repo: str, number: int, *, run_url: str, now: datetime
) -> tuple[str, str]:
    """Returns the verdict for the issue and, when it is run, the prompt. A run first
    comments the marker, so the next gate sees the start."""
    issue = json.loads(api(f"repos/{repo}/issues/{number}"))
    timeline = [
        json.loads(line)
        for line in api(
            f"repos/{repo}/issues/{number}/timeline?per_page=100",
            *("--paginate", "--jq", ".[] | tojson"),
        ).splitlines()
        if line
    ]
    reason = skip(issue, timeline, now)
    if reason:
        return f"skip {reason}", ""
    write(
        f"repos/{repo}/issues/{number}/comments",
        *(
            "-X",
            "POST",
            "-f",
            f"body={MARKER}\nAn agent works on this: [run]({run_url}).",
        ),
    )
    return "run", prompt(number, issue["title"])


def main(argv: list[str]) -> None:
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest="command", required=True)
    d = sub.add_parser("dispatch")
    d.add_argument("issues", type=Path)
    d.add_argument("--ref", required=True)
    g = sub.add_parser("gate")
    g.add_argument("issue", type=int)
    g.add_argument("--run-url", required=True)
    g.add_argument("--output", type=Path)
    args = parser.parse_args(argv[1:])
    repo = os.environ["GITHUB_REPOSITORY"]

    def write(*a: str) -> str:
        return gh.api(*a, retry=False)

    if args.command == "dispatch":
        touched = json.loads(args.issues.read_text()) if args.issues.exists() else []
        numbers = issue_numbers(touched)
        print("Issues: " + (", ".join(f"#{n}" for n in numbers) or "none"))
        errors = dispatch(write, repo, args.ref, numbers)
        if errors:
            sys.exit("Agent - Flake did not start for:\n" + "\n".join(errors))
        return
    verdict, text = gate(
        gh.api, write, repo, args.issue, run_url=args.run_url, now=datetime.now(UTC)
    )
    print(f"#{args.issue}: {verdict}")
    if args.output and text:
        delimiter = os.urandom(16).hex()
        with args.output.open("a") as f:
            f.write(f"run=true\nprompt<<{delimiter}\n{text}{delimiter}\n")


if __name__ == "__main__":
    main(sys.argv)
