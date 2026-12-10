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
hold an outage open. A wait retries a connection or transport error until the timeout,
as the Core can be down while a test waits. Any other error, such as a key or channel
that the Core does not find, raises at once."""

from collections.abc import Callable

import urllib3.exceptions
import websockets.exceptions

import freighter
import synnax as sy
from x.timing import SYSTEM_CLOCK, Clock

_INTERVAL = 100 * sy.TimeSpan.MILLISECOND

# Freighter wraps the errors of a request, but not those of a WebSocket or of an HTTP
# body that streams.
_OUTAGE_ERRORS = (
    ConnectionError,
    TimeoutError,
    freighter.Interrupted,
    freighter.StreamClosed,
    freighter.Timeout,
    freighter.Unreachable,
    urllib3.exceptions.ProtocolError,
    urllib3.exceptions.TimeoutError,
    websockets.exceptions.ConnectionClosed,
    websockets.exceptions.InvalidHandshake,
)


def _poll[T](
    find: Callable[[], T | None],
    *,
    timeout: sy.CrudeTimeSpan,
    clock: Clock,
    describe: Callable[[], str],
) -> T:
    error: Exception | None = None

    def attempt() -> T | None:
        nonlocal error
        try:
            found = find()
        except _OUTAGE_ERRORS as e:
            error = e
            return None
        error = None
        return found

    found = sy.poll(attempt, timeout=timeout, interval=_INTERVAL, clock=clock)
    if found is None:
        raise TimeoutError(describe()) from error
    return found


def rack(
    client: sy.Synnax,
    accept: Callable[[sy.rack.Status], bool],
    *,
    since: sy.TimeStamp,
    timeout: sy.CrudeTimeSpan,
    key: sy.rack.Key | None = None,
    clock: Clock = SYSTEM_CLOCK,
) -> sy.Rack:
    """Returns a rack with a status written after since that accept passes.

    :param key: The rack to wait on. Defaults to any rack that is not embedded in a
        Core.
    :param clock: The clock to time out and sleep on. Defaults to the host's clock.
    :raises TimeoutError: If no rack has such a status within timeout, from the last
        error when the last poll failed.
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

    return _poll(
        find,
        timeout=timeout,
        clock=clock,
        describe=lambda: f"no rack status after {since} passed in {timeout}: {last}",
    )


def task(
    client: sy.Synnax,
    key: sy.task.Key,
    accept: Callable[[sy.task.Status], bool],
    *,
    since: sy.TimeStamp,
    timeout: sy.CrudeTimeSpan,
    clock: Clock = SYSTEM_CLOCK,
) -> sy.task.Status:
    """Returns the status of the task once one written after since passes accept.

    :raises TimeoutError: If no such status arrives within timeout, from the last
        error when the last poll failed.
    """
    last: sy.task.Status | None = None

    def find() -> sy.task.Status | None:
        nonlocal last
        last = client.tasks.retrieve(key, include_status=True).status
        if last is not None and last.time > since and accept(last):
            return last
        return None

    return _poll(
        find,
        timeout=timeout,
        clock=clock,
        describe=lambda: (
            f"no status of task {key} after {since} passed in {timeout}: {last}"
        ),
    )


def samples(
    client: sy.Synnax,
    channel: str,
    count: int,
    *,
    since: sy.TimeStamp,
    timeout: sy.CrudeTimeSpan,
    clock: Clock = SYSTEM_CLOCK,
) -> int:
    """Returns the number of samples of channel after since, once it is at least
    count.

    :raises TimeoutError: If fewer than count arrive within timeout, from the last
        error when the last poll failed.
    """
    got = 0

    def find() -> int | None:
        nonlocal got
        got = len(client.read(sy.TimeRange(since, sy.TimeStamp.now()), channel))
        return got if got >= count else None

    return _poll(
        find,
        timeout=timeout,
        clock=clock,
        describe=lambda: (
            f"{got} of {count} samples of {channel} after {since} in {timeout}"
        ),
    )
