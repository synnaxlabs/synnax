#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Exits with OUTAGE when each login of a shared seat's agent is at a usage limit, so
the controller leaves every seat of that agent stopped until a limit resets. When no
login will reset, because each is expired or broken or none is stored, it prints the
state but passes: the daily login check reports that case.

    uv run login_check.py
    uv run login_check.py --failed-before

Run by the Check - Runners workflow. Reads the tags of the logins and of the seat
instances, never a login token. Prints one line for each shared agent that has a seat,
with no login name. With --failed-before, it prints whether the last finished usage
check of a scheduled run found an outage, so the workflow posts an outage only once.
"""

import argparse
import os
import urllib.request
from collections.abc import Callable
from dataclasses import replace
from datetime import UTC, datetime

from aws import AWS
from github import API, REPO, send
from logins import Login, Logins
from seats import SHARED, seat_labels

# The exit code for a usage outage, apart from 1 for an error.
OUTAGE = 3
# The workflow job that runs this check, and its step that fails only on an outage.
JOB = "Check the Claude login usage"
STEP = "Fail while every login is at a usage limit"
WORKFLOW = "check.runners.yaml"


def recovers(logins: dict[str, Login], *, agent: str, now: int) -> int | None:
    """The first time from now, in Unix seconds, at which a seat of the agent can
    start on one of its logins, or None when none can until a person stores a token.
    A login with the most holders counts as usable, because its seats are up."""
    times = []
    for login in logins.values():
        at = max(now, login.limited_until)
        if login.agent == agent and replace(login, holders=[]).usable(now=at):
            times.append(at)
    return min(times, default=None)


def check(
    logins: dict[str, Login], *, seats: dict[str, dict], now: int
) -> tuple[bool, list[str]]:
    """Whether no shared agent with a seat waits on a usage limit, and one line for
    each shared agent with a seat in seats, which maps instance id to its info."""
    ok = True
    lines = []
    for agent in sorted(SHARED):
        pools = sorted(
            {
                info["tags"]["pool"]
                for info in seats.values()
                if seat_labels(info["tags"]) and info["tags"]["agent"] == agent
            }
        )
        if not pools:
            continue
        at = recovers(logins, agent=agent, now=now)
        if at == now:
            lines.append(f"{agent} logins: usable")
            continue
        stopped = " and ".join(pools)
        line = f"{agent} logins: none usable, so {stopped} seats stay stopped."
        if at is None:
            line += " Each is expired or broken, or none is stored: store a new token"
        else:
            ok = False
            reset = datetime.fromtimestamp(at, UTC)
            line += f" The first usage limit resets {reset:%Y-%m-%d %H:%M} UTC"
        lines.append(line)
    return ok, lines


def failed_before(get: Callable[[str], dict]) -> bool:
    """Whether the last finished usage check of a scheduled run found an outage, not
    an error. get returns the JSON body of a GitHub API path. The daily run skips the
    check, so it looks past runs with no finished check."""
    runs = get(
        f"/repos/{REPO}/actions/workflows/{WORKFLOW}/runs"
        "?event=schedule&status=completed&per_page=5"
    )
    for run in runs["workflow_runs"]:
        for job in get(f"/repos/{REPO}/actions/runs/{run['id']}/jobs")["jobs"]:
            if job["name"] == JOB and job["conclusion"] in ("success", "failure"):
                return any(
                    step["name"] == STEP and step["conclusion"] == "failure"
                    for step in job.get("steps", [])
                )
    return False


def get(path: str) -> dict:
    headers = {
        "Accept": "application/vnd.github+json",
        "Authorization": f"Bearer {os.environ['GITHUB_TOKEN']}",
    }
    return send(urllib.request.Request(f"{API}{path}", headers=headers))


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--failed-before", action="store_true")
    if parser.parse_args().failed_before:
        print(str(failed_before(get)).lower(), flush=True)
        return 0
    aws = AWS()
    # The role names the holders of a login, which this check never writes.
    logins = Logins(secrets=aws.secrets, role="").read()
    now = int(datetime.now(UTC).timestamp())
    ok, lines = check(logins, seats=aws.instances(), now=now)
    print("\n".join(lines), flush=True)
    return 0 if ok else OUTAGE


if __name__ == "__main__":
    raise SystemExit(main())
