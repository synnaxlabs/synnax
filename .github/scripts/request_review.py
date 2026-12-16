#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Requests a review of a review/human pull request that a bot opened, once it is
ready.

    python3 request_review.py <pr_number> <head_sha>
    python3 request_review.py --waiting <pulls.json>

Check - Review runs it when the Review gate passes head_sha. The gate holds the tier
label, the hold label, and the Sedosaur 5/5 of the head. This script holds the other
rules of a ready pull request: open, not a draft, no conflicts, each other required
check of the head green, no open review thread, and no request for changes from a
person. It asks REVIEWER only while nobody was ever asked to review the pull request or
reviewed it, so a push after the request asks nobody again, and a request stays when the
pull request stops being ready. A pull request that a person opened gets no request,
since its author asks. With --waiting, it prints the number of each Dependabot pull
request in <pulls.json> that waits for its first request, one per line; Relay - Sweep
writes that file.
Environment: GH_TOKEN, GITHUB_REPOSITORY, and REVIEWER without --waiting.
"""

import json
import os
import subprocess
import sys
import time
from collections.abc import Callable
from pathlib import Path
from typing import Any
from urllib.parse import quote

import gh

HUMAN = "review/human"
GATE = "Review gate"
# The conclusions that GitHub accepts for a required check.
GREEN = ("success", "skipped", "neutral")
DEPENDABOT = "dependabot[bot]"
MERGEABLE_READS = 3
MERGEABLE_WAIT = 5.0

Api = Callable[..., str]

QUERY = """query($owner: String!, $name: String!, $pr: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $pr) {
    state isDraft mergeable headRefOid baseRefName author { __typename }
    labels(first: 100) { nodes { name } }
    reviewThreads(first: 100) { nodes { isResolved } }
    latestOpinionatedReviews(first: 100) { nodes { state author { __typename } } }
  } } }"""


def read_pull(
    api: Api, repo: str, number: int, *, sleep: Callable[[float], None]
) -> dict[str, Any]:
    owner, name = repo.split("/")

    def read() -> dict[str, Any]:
        out = api(
            "graphql",
            "-f",
            f"query={QUERY}",
            "-f",
            f"owner={owner}",
            "-f",
            f"name={name}",
            "-F",
            f"pr={number}",
            "--jq",
            ".data.repository.pullRequest",
        )
        pull: dict[str, Any] = json.loads(out)
        return pull

    pull = read()
    # GitHub computes mergeable in the background after the first read.
    for _ in range(MERGEABLE_READS - 1):
        if pull["state"] != "OPEN" or pull["mergeable"] != "UNKNOWN":
            break
        sleep(MERGEABLE_WAIT)
        pull = read()
    return pull


def required_checks(api: Api, repo: str, base: str) -> list[str]:
    """Returns the checks that the rulesets of base require, other than the gate."""
    contexts = json.loads(
        api(
            f"repos/{repo}/rules/branches/{quote(base, safe='')}?per_page=100",
            "--jq",
            '[.[] | select(.type == "required_status_checks")'
            " | .parameters.required_status_checks[].context]",
        )
    )
    return sorted(set(contexts) - {GATE})


def check_state(api: Api, repo: str, *, sha: str, name: str) -> str:
    """Returns the conclusion of the newest check run named name on sha, its status
    while it runs, else the state of the commit status named name, else "missing"."""
    runs: list[dict[str, Any]] = json.loads(
        api(
            f"repos/{repo}/commits/{sha}/check-runs"
            f"?check_name={quote(name, safe='')}&filter=all&per_page=100",
            "--jq",
            "[.check_runs[] | {status, conclusion, started_at}]",
        )
    )
    if runs:
        run = max(runs, key=lambda r: r["started_at"] or "")
        state: str = (
            run["conclusion"] if run["status"] == "completed" else run["status"]
        )
        return state
    # The combined status holds the newest status of each context.
    statuses: list[dict[str, str]] = json.loads(
        api(
            f"repos/{repo}/commits/{sha}/status?per_page=100",
            "--jq",
            "[.statuses[] | {context, state}]",
        )
    )
    return next((s["state"] for s in statuses if s["context"] == name), "missing")


def blockers(pull: dict[str, Any], *, sha: str, checks: dict[str, str]) -> list[str]:
    """Names each rule of a ready pull request that pull fails."""
    if pull["state"] != "OPEN":
        return [pull["state"].lower()]
    out = []
    if pull["headRefOid"] != sha:
        out.append("the head moved")
    if pull["author"] is None or pull["author"]["__typename"] != "Bot":
        out.append("a person opened it")
    if HUMAN not in {label["name"] for label in pull["labels"]["nodes"]}:
        out.append(f"not {HUMAN}")
    if pull["isDraft"]:
        out.append("draft")
    if pull["mergeable"] == "CONFLICTING":
        out.append("conflicts")
    elif pull["mergeable"] != "MERGEABLE":
        out.append("mergeable unknown")
    out.extend(
        f"{n} {state}" for n, state in sorted(checks.items()) if state not in GREEN
    )
    threads = sum(not t["isResolved"] for t in pull["reviewThreads"]["nodes"])
    if threads:
        out.append(f"{threads} open threads")
    if any(
        r["state"] == "CHANGES_REQUESTED"
        and r["author"] is not None
        and r["author"]["__typename"] != "Bot"
        for r in pull["latestOpinionatedReviews"]["nodes"]
    ):
        out.append("changes requested")
    return out


def timeline(api: Api, repo: str, number: int) -> list[dict[str, Any]]:
    """Returns the events of the pull request, oldest first."""
    out = api(
        "--paginate",
        f"repos/{repo}/issues/{number}/timeline?per_page=100",
        "--jq",
        '.[] | {event, bot: (.user.type == "Bot")}',
    )
    return [json.loads(line) for line in out.split("\n") if line]


def engaged(events: list[dict[str, Any]]) -> bool:
    """Returns whether anyone was ever asked to review the pull request, or a person
    reviewed it. A bot's review, such as Sedosaur's, does not count."""
    return any(
        e["event"] == "review_requested" or (e["event"] == "reviewed" and not e["bot"])
        for e in events
    )


def request(
    api: Api,
    write: Api,
    repo: str,
    *,
    number: int,
    sha: str,
    reviewer: str,
    sleep: Callable[[float], None] = time.sleep,
) -> str:
    """Requests a review from reviewer when the pull request is ready and nobody is
    engaged. Returns the decision."""
    pull = read_pull(api, repo, number, sleep=sleep)
    if pull["state"] != "OPEN" or pull["headRefOid"] != sha:
        return "unchanged: " + ", ".join(blockers(pull, sha=sha, checks={}))
    checks = {
        name: check_state(api, repo, sha=sha, name=name)
        for name in required_checks(api, repo, pull["baseRefName"])
    }
    found = blockers(pull, sha=sha, checks=checks)
    if found:
        return "not ready: " + ", ".join(found)
    if engaged(timeline(api, repo, number)):
        return "unchanged: a reviewer was asked or reviewed"
    write(
        f"repos/{repo}/pulls/{number}/requested_reviewers",
        "-X",
        "POST",
        "-f",
        f"reviewers[]={reviewer}",
    )
    return f"requested {reviewer}"


def waiting(api: Api, repo: str, pulls: list[dict[str, Any]]) -> list[int]:
    """Returns each review/human pull request of Dependabot that nobody was ever asked
    to review and no person reviewed. CI of Dependabot cannot start Check - Review, so
    Relay - Sweep sends these to it whatever their age. The CI of other bots starts it
    on each pass."""
    out = []
    for p in pulls:
        if (
            p["isCrossRepository"]
            or p["author"] != DEPENDABOT
            or HUMAN not in p["labels"]
            or p["requested"]
        ):
            continue
        if not engaged(timeline(api, repo, p["number"])):
            out.append(p["number"])
    return out


def _write(*args: str) -> str:
    return gh.api(*args, retry=False)


def main() -> None:
    if sys.argv[1] == "--waiting":
        pulls = json.loads(Path(sys.argv[2]).read_text())
        repo = os.environ["GITHUB_REPOSITORY"]
        try:
            numbers = waiting(gh.api, repo, pulls)
        except subprocess.CalledProcessError as e:
            # Keeps the status of gh_api.sh, so a caller can tell a GitHub fault (75).
            sys.exit(e.returncode)
        print("\n".join(str(n) for n in numbers))
        return
    reviewer = os.environ.get("REVIEWER", "").strip()
    if not reviewer:
        print("no REVIEWER set")
        return
    decision = request(
        gh.api,
        _write,
        os.environ["GITHUB_REPOSITORY"],
        number=int(sys.argv[1]),
        sha=sys.argv[2],
        reviewer=reviewer,
    )
    print(f"#{sys.argv[1]}: {decision}")


if __name__ == "__main__":
    main()
