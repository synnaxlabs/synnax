#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Exits with OUTAGE when each login of a shared seat's agent is at a usage limit, so
the controller leaves every seat of that agent stopped until a limit resets. Exits with
LOW when usage limits leave at most FEW logins usable. When no login will reset, because
each is expired or broken or none is stored, it prints the state but passes: the daily
login check reports that case.

    uv run login_check.py
    uv run login_check.py --last-kind
    uv run login_check.py --warned

Run by the Check - Runners workflow. Reads the tags of the logins and of the seat
instances, never a login token. Prints one line for each shared agent that has a seat,
with no login name. With --last-kind, it prints the kind of the last finished usage
check of a scheduled run, so the workflow posts each kind of failure only once. With
--warned, it prints whether a check of the last day already warned, so a login that
resets and reaches its limit again does not repeat the warning.
"""

import argparse
import os
import urllib.request
from collections.abc import Callable, Iterator
from dataclasses import replace
from datetime import UTC, datetime

from aws import AWS
from github import API, REPO, send
from logins import Login, Logins
from seats import SHARED, seat_labels

# The exit codes for a usage outage and for few usable logins, apart from 1 for an
# error.
OUTAGE = 3
LOW = 4
FEW = 2
# The workflow job that runs this check, its step that fails only on an outage, and its
# step that runs only when few logins are usable.
JOB = "Check the Claude login usage"
STEP = "Fail while every login is at a usage limit"
LOW_STEP = "Note that few logins are usable"
WORKFLOW = "check.runners.yaml"


def starts(logins: dict[str, Login], *, agent: str, now: int) -> list[int]:
    """The first time from now, in Unix seconds, at which a seat can start on each login
    of the agent, earliest first. A login that needs a new token has none. A login with
    the most holders counts as usable, because its seats are up."""
    times = []
    for login in logins.values():
        at = max(now, login.limited_until)
        if login.agent == agent and replace(login, holders=[]).usable(now=at):
            times.append(at)
    return sorted(times)


def check(
    logins: dict[str, Login], *, seats: dict[str, dict], now: int
) -> tuple[int, list[str]]:
    """The exit code, and one line for each shared agent with a seat in seats, which
    maps instance id to its info."""
    code = 0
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
        times = starts(logins, agent=agent, now=now)
        usable = times.count(now)
        resets = [datetime.fromtimestamp(t, UTC) for t in times[usable:]]
        if usable > FEW or (usable and not resets):
            lines.append(f"{agent} logins: usable")
            continue
        if usable:
            code = code or LOW
            lines.append(
                f"{agent} logins: only {usable} of {len(times)} usable. The next usage"
                f" limit resets {resets[0]:%Y-%m-%d %H:%M} UTC"
            )
            continue
        stopped = " and ".join(pools)
        line = f"{agent} logins: none usable, so {stopped} seats stay stopped."
        if not resets:
            line += " Each is expired or broken, or none is stored: store a new token"
        else:
            code = OUTAGE
            line += f" The first usage limit resets {resets[0]:%Y-%m-%d %H:%M} UTC"
        lines.append(line)
    return code, lines


def finished(
    get: Callable[[str], dict], *, runs: int
) -> Iterator[tuple[bool, dict[str, str]]]:
    """Whether each finished usage check in the last scheduled runs passed, and the
    conclusion of each of its steps by name, newest first. get returns the JSON body of
    a GitHub API path. The daily run skips the check, so it yields nothing."""
    found = get(
        f"/repos/{REPO}/actions/workflows/{WORKFLOW}/runs"
        f"?event=schedule&status=completed&per_page={runs}"
    )
    for run in found["workflow_runs"]:
        for job in get(f"/repos/{REPO}/actions/runs/{run['id']}/jobs")["jobs"]:
            if job["name"] == JOB and job["conclusion"] in ("success", "failure"):
                steps = {s["name"]: s["conclusion"] for s in job.get("steps", [])}
                yield job["conclusion"] == "success", steps


def last_kind(get: Callable[[str], dict]) -> str:
    """The kind of the last finished usage check: passed, outage, error, or none when no
    check finished. A check that only failed to post its warning passed."""
    for passed, steps in finished(get, runs=5):
        if passed or steps.get(LOW_STEP) == "success":
            return "passed"
        return "outage" if steps.get(STEP) == "failure" else "error"
    return "none"


def warned(get: Callable[[str], dict]) -> bool:
    """Whether a check of the last day found few usable logins or an outage, so a person
    knows. A check that failed to post its warning does not count."""
    # A day has 24 hourly runs and the daily run.
    return any(
        (passed and steps.get(LOW_STEP) == "success") or steps.get(STEP) == "failure"
        for passed, steps in finished(get, runs=25)
    )


def get(path: str) -> dict:
    headers = {
        "Accept": "application/vnd.github+json",
        "Authorization": f"Bearer {os.environ['GITHUB_TOKEN']}",
    }
    return send(urllib.request.Request(f"{API}{path}", headers=headers))


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--last-kind", action="store_true")
    parser.add_argument("--warned", action="store_true")
    args = parser.parse_args()
    if args.last_kind:
        print(last_kind(get), flush=True)
        return 0
    if args.warned:
        print(str(warned(get)).lower(), flush=True)
        return 0
    aws = AWS()
    # The role names the holders of a login, which this check never writes.
    logins = Logins(secrets=aws.secrets, role="").read()
    now = int(datetime.now(UTC).timestamp())
    code, lines = check(logins, seats=aws.instances(), now=now)
    print("\n".join(lines), flush=True)
    return code


if __name__ == "__main__":
    raise SystemExit(main())
