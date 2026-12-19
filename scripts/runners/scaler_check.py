#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when the runner scaler has been off for longer than LIMIT. While it is off, the
controller starts and stops no runner or seat, so a seat that stops stays down.

    uv run scaler_check.py --username controller --secure --ca-cert <path>

Run on Sandbox-Windows by the synnax-runner-scaler-check SSM document, which the Check -
Runners workflow sends. Prints one line that starts with "scaler".
"""

import argparse
from datetime import UTC
from typing import Protocol

import synnax as sy

from common import Frame, Samples, add_connection_args, connect, parameter_store
from scaler import BEAT_WINDOW, SCALER_CMD, SCALER_ENABLED

LIMIT = 30 * sy.TimeSpan.MINUTE
# Longer than LIMIT, so the line gives the length of a long off span.
LOOKBACK = 1 * sy.TimeSpan.DAY


class TimedFrame(Frame, Protocol):
    def time(self, key: str | int, /) -> Samples: ...


class Core(Protocol):
    """The part of the Core that reads the scaler state."""

    def read(self, tr: sy.TimeRange, channels: list[str], /) -> TimedFrame: ...


def check(client: Core, *, now: sy.TimeStamp) -> tuple[bool, str]:
    """Whether the scaler is on or off for at most LIMIT, and a line that says so. Fails
    when the controller beat no state for BEAT_WINDOW."""
    frame = client.read(sy.TimeRange(now - LOOKBACK, now), [SCALER_ENABLED])
    states = frame.get(SCALER_ENABLED) or []
    times = frame.time(SCALER_ENABLED) if states else []
    beats = [
        (t, bool(states[i]))
        for i in range(min(len(times), len(states)))
        if isinstance(t := times[i], sy.TimeStamp)
    ]
    if not beats or now - beats[-1][0] > BEAT_WINDOW:
        return False, f"scaler state: none in the last {BEAT_WINDOW}"
    if beats[-1][1]:
        return True, "scaler on"
    last_on = max((t for t, on in beats if on), default=None)
    since = min(t for t, on in beats if last_on is None or t > last_on)
    off = sy.TimeSpan(int(now - since) // int(sy.TimeSpan.MINUTE) * sy.TimeSpan.MINUTE)
    stamp = f"{since.datetime().astimezone(UTC):%Y-%m-%d %H:%M} UTC"
    # With no beat on in LOOKBACK, the scaler was off before the first beat too.
    over = "over " if last_on is None else ""
    line = f"scaler off for {over}{off}, since {stamp}"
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
