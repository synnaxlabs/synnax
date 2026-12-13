#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when the runner scaler has been off for longer than LIMIT, or when the
controller's polls have failed for longer than STALL_LIMIT. In both cases the controller
starts and stops no runner or seat, so queued jobs wait and a seat that stops stays
down.

    uv run scaler_check.py --username controller --secure --ca-cert <path>

Run on Sandbox-Windows by the synnax-runner-scaler-check SSM document, which the Check -
Runners workflow sends. Prints one line that starts with "scaler".
"""

import argparse
from datetime import UTC
from typing import Protocol

import synnax as sy

from common import Frame, add_connection_args, connect, parameter_store
from controller import HEARTBEAT
from scaler import BEAT_WINDOW, SCALER_CMD, SCALER_ENABLED, SCALER_ENABLED_INDEX

LIMIT = 30 * sy.TimeSpan.MINUTE
# A poll fails for a moment when GitHub or AWS does, so a short stretch passes.
STALL_LIMIT = 10 * sy.TimeSpan.MINUTE
HEARTBEAT_INDEX = f"{HEARTBEAT}_time"
# Longer than LIMIT, so the line gives the length of a long off span.
LOOKBACK = 1 * sy.TimeSpan.DAY


class Core(Protocol):
    """The part of the Core that reads the scaler state."""

    def read(self, tr: sy.TimeRange, channels: list[str], /) -> Frame: ...


Beats = list[tuple[sy.TimeStamp, bool]]


def read_beats(client: Core, tr: sy.TimeRange, *, index: str, channel: str) -> Beats:
    frame = client.read(tr, [index, channel])
    times = frame.get(index) or []
    states = frame.get(channel) or []
    return [
        (t, bool(states[i]))
        for i in range(min(len(times), len(states)))
        if isinstance(t := times[i], sy.TimeStamp)
    ]


def false_since(beats: Beats) -> tuple[sy.TimeStamp, bool]:
    """The start of the false stretch that ends beats, and whether a true beat came
    before it."""
    last_true = max((t for t, v in beats if v), default=None)
    since = min(t for t, _ in beats if last_true is None or t > last_true)
    return since, last_true is not None


def stretch(since: sy.TimeStamp, *, now: sy.TimeStamp) -> str:
    span = sy.TimeSpan(int(now - since) // int(sy.TimeSpan.MINUTE) * sy.TimeSpan.MINUTE)
    return f"{span}, since {since.datetime().astimezone(UTC):%Y-%m-%d %H:%M} UTC"


def check(client: Core, *, now: sy.TimeStamp) -> tuple[bool, str]:
    """Whether the scaler is on or off for at most LIMIT, and a line that says so. Fails
    when the controller beat no state for BEAT_WINDOW, or when its polls have failed
    for longer than STALL_LIMIT."""
    tr = sy.TimeRange(now - LOOKBACK, now)
    beats = read_beats(client, tr, index=SCALER_ENABLED_INDEX, channel=SCALER_ENABLED)
    if not beats or now - beats[-1][0] > BEAT_WINDOW:
        return False, f"scaler state: none in the last {BEAT_WINDOW}"
    health = read_beats(client, tr, index=HEARTBEAT_INDEX, channel=HEARTBEAT)
    if health and not health[-1][1]:
        since, _ = false_since(health)
        if now - since > STALL_LIMIT:
            failing = stretch(since, now=now)
            return False, f"scaler stalled: controller polls failing for {failing}"
    if beats[-1][1]:
        return True, "scaler on"
    since, was_on = false_since(beats)
    # With no beat on in LOOKBACK, the scaler was off before the first beat too.
    line = f"scaler off for {'' if was_on else 'over '}{stretch(since, now=now)}"
    if now - since > LIMIT:
        return False, f"{line}. Turn it on with {SCALER_CMD}"
    return True, line


def main() -> int:
    p = argparse.ArgumentParser(description=(__doc__ or "").split("\n", 1)[0])
    add_connection_args(p)
    client = connect(p.parse_args(), store=parameter_store())
    try:
        passed, line = check(client, now=sy.TimeStamp.now())
    finally:
        client.close()
    print(line, flush=True)
    return 0 if passed else 1


if __name__ == "__main__":
    raise SystemExit(main())
