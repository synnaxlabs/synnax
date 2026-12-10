#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when no shared login can start a seat now: each login of the seat's agent is
at a usage limit, has expired, or is broken, or none is stored. The controller then
leaves every seat of that agent stopped.

    uv run login_check.py

Run by the Check - Runners workflow. Reads the tags of the logins and of the seat
instances, never a token. Prints one line for each shared agent that has a seat, with no
login name.
"""

from dataclasses import replace
from datetime import UTC, datetime

from aws import AWS
from logins import Login, Logins
from seats import SHARED, seat_labels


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
    """Whether a login can start a seat of each shared agent now, and one line for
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
        ok = False
        stopped = " and ".join(pools)
        line = f"{agent} logins: none usable, so {stopped} seats stay stopped."
        if at is None:
            line += " Each is expired or broken, or none is stored: store a new token"
        else:
            reset = datetime.fromtimestamp(at, UTC)
            line += f" The first usage limit resets {reset:%Y-%m-%d %H:%M} UTC"
        lines.append(line)
    return ok, lines


def main() -> int:
    aws = AWS()
    # The role names the holders of a login, which this check never writes.
    logins = Logins(secrets=aws.secrets, role="").read()
    now = int(datetime.now(UTC).timestamp())
    ok, lines = check(logins, seats=aws.instances(), now=now)
    print("\n".join(lines), flush=True)
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
