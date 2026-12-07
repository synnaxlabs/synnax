#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""Polls a Core for an effect that a test waits on: a rack status, a task status, or a
sample count newer than a time. Each wait fails at its timeout, so a test sleeps only to
hold an outage open."""

import time
from collections.abc import Callable

import synnax as sy
from x.timing import Clock

_INTERVAL = 100 * sy.TimeSpan.MILLISECOND


class _SystemClock:
    def now(self) -> int:
        return time.perf_counter_ns()

    def sleep(self, span: int) -> None:
        time.sleep(span / 1e9)


_SYSTEM_CLOCK = _SystemClock()


def rack(
    client: sy.Synnax,
    accept: Callable[[sy.rack.Status], bool],
    *,
    since: sy.TimeStamp,
    timeout: sy.CrudeTimeSpan,
    key: sy.rack.Key | None = None,
    clock: Clock = _SYSTEM_CLOCK,
) -> sy.Rack:
    """Returns a rack with a status written after since that accept passes.

    :param key: The rack to wait on. Defaults to any rack that is not embedded in a
        Core.
    :param clock: The clock to time out and sleep on. Defaults to the host's clock.
    :raises TimeoutError: If no rack has such a status within timeout.
    """
    last: list[sy.rack.Status | None] = []

    def find() -> sy.Rack | None:
        nonlocal last
        racks = (
            [client.racks.retrieve(key, include_status=True)]
            if key is not None
            else client.racks.retrieve(embedded=False, include_status=True)
        )
        last = [r.status for r in racks]
        for r in racks:
            if r.status is not None and r.status.time > since and accept(r.status):
                return r
        return None

    found = sy.poll(find, timeout=timeout, interval=_INTERVAL, clock=clock)
    if found is None:
        raise TimeoutError(f"no rack status after {since} passed in {timeout}: {last}")
    return found


def task(
    client: sy.Synnax,
    key: sy.task.Key,
    accept: Callable[[sy.task.Status], bool],
    *,
    since: sy.TimeStamp,
    timeout: sy.CrudeTimeSpan,
    clock: Clock = _SYSTEM_CLOCK,
) -> sy.task.Status:
    """Returns the status of the task once one written after since passes accept.

    :raises TimeoutError: If no such status arrives within timeout.
    """
    last: sy.task.Status | None = None

    def find() -> sy.task.Status | None:
        nonlocal last
        last = client.tasks.retrieve(key, include_status=True).status
        if last is not None and last.time > since and accept(last):
            return last
        return None

    found = sy.poll(find, timeout=timeout, interval=_INTERVAL, clock=clock)
    if found is None:
        raise TimeoutError(
            f"no status of task {key} after {since} passed in {timeout}: {last}"
        )
    return found


def samples(
    client: sy.Synnax,
    channel: str,
    count: int,
    *,
    since: sy.TimeStamp,
    timeout: sy.CrudeTimeSpan,
    clock: Clock = _SYSTEM_CLOCK,
) -> int:
    """Returns the number of samples of channel after since, once it is at least
    count.

    :raises TimeoutError: If fewer than count arrive within timeout.
    """
    got = 0

    def find() -> int | None:
        nonlocal got
        got = len(client.read(sy.TimeRange(since, sy.TimeStamp.now()), channel))
        return got if got >= count else None

    found = sy.poll(find, timeout=timeout, interval=_INTERVAL, clock=clock)
    if found is None:
        raise TimeoutError(
            f"{got} of {count} samples of {channel} after {since} in {timeout}"
        )
    return found
