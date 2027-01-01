#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import math
import time
from collections.abc import Callable
from dataclasses import dataclass

from freighter.exceptions import Unreachable

_DEFAULT_INTERVAL = 5.0
_DEFAULT_TIMEOUT_FACTOR = 3
# The most that the server clock may run slower than the local clock, as a fraction.
_MAX_CLOCK_DRIFT = 1e-3
# A stream past its deadline fails after this many waits in a row bring no message.
_GRACE_WAITS = 5
# The seconds of each wait.
_GRACE_WAIT = 0.1
# The request parameter in which a client asks for keep-alives, in nanoseconds.
_PARAM = "freighterctxkeep_alive"


@dataclass(frozen=True)
class KeepAlive:
    """Detects a stream that stalls after it opens while its socket stays open.

    :param interval: Seconds between the keep-alives that the server sends. Zero asks
        for none. The Go server rejects a nonzero interval under one second, so the
        stream fails to open.
    :param timeout: Seconds after the server sent its last keep-alive at which a read
        fails with Unreachable. None is three intervals, and zero or infinity sets no
        limit. It applies only when the server sends keep-alives. The server sends a
        large message in parts, so a keep-alive waits behind at most one part and the
        data that the link buffers. The timeout must also cover these on the slowest
        link. Data messages do not reset the deadline.
    :raises ValueError: If the interval is negative or under one nanosecond, the
        timeout is negative, or the timeout is not longer than a nonzero interval.
    """

    interval: float = _DEFAULT_INTERVAL
    timeout: float | None = None

    def __post_init__(self) -> None:
        if self.interval < 0:
            raise ValueError(f"keep-alive interval {self.interval}s is negative")
        if 0 < self.interval < 1e-9:
            raise ValueError(f"keep-alive interval {self.interval}s is under 1ns")
        if self.timeout is not None and self.timeout < 0:
            raise ValueError(f"keep-alive timeout {self.timeout}s is negative")
        limit = self.limit
        if self.interval > 0 and limit is not None and limit <= self.interval:
            raise ValueError(
                f"keep-alive timeout {limit}s must be longer than the interval "
                f"{self.interval}s"
            )

    @property
    def limit(self) -> float | None:
        """The timeout in seconds, or None for no limit."""
        timeout = (
            self.interval * _DEFAULT_TIMEOUT_FACTOR
            if self.timeout is None
            else self.timeout
        )
        return None if timeout == 0 or math.isinf(timeout) else timeout

    def query(self) -> str:
        """Returns the query string that asks the server for keep-alives."""
        if self.interval == 0:
            return ""
        return f"?{_PARAM}={round(self.interval * 1e9)}"


class Liveness:
    """Tracks when a stream must presume its link stalled. A read can come long after
    a keep-alive arrives, so the deadline counts from when the server sent its newest
    keep-alive, not from when the client read it. The smallest gap between the local
    receive time and the server's elapsed stamp cancels clock skew. The gap may rise
    slowly, so that clock drift does not age fresh keep-alives.
    """

    def __init__(
        self,
        keep_alive: KeepAlive,
        endpoint: str,
        now: Callable[[], float] = time.monotonic,
    ) -> None:
        self._limit = keep_alive.limit
        self._endpoint = endpoint
        self._now = now
        start = now()
        self._last_sent = start
        self._last_receipt = start
        self._offset = math.inf
        # The waits left before an overdue stream fails, or None before the first one.
        self._waits: int | None = None
        self._wait_end = start
        self.armed = False

    def receive(self, data: str) -> None:
        """Ages a keep-alive by its elapsed stamp. The first one arms the deadline.

        :raises ValueError: If the text message is not a keep-alive.
        """
        try:
            msg = json.loads(data)
        except json.JSONDecodeError as e:
            raise ValueError(f"unexpected text message: {data}") from e
        if (
            not isinstance(msg, dict)
            or msg.get("type") != "keep_alive"
            or not isinstance(msg.get("elapsed"), int)
        ):
            raise ValueError(f"unexpected text message: {data}")
        now = self._now()
        drift = _MAX_CLOCK_DRIFT * (now - self._last_receipt)
        sent = msg["elapsed"] / 1e9
        self._offset = min(now - sent, self._offset + drift)
        self._last_receipt = now
        self._last_sent = max(self._last_sent, sent + self._offset)
        self._waits = None
        self.armed = True

    def overdue(self) -> bool:
        """Returns whether the deadline has passed."""
        remaining = self.remaining()
        return remaining is not None and remaining <= 0

    def remaining(self) -> float | None:
        """Returns the seconds until the deadline, or None when there is none."""
        if not self.armed or self._limit is None:
            return None
        return self._last_sent + self._limit - self._now()

    def grace(self) -> float:
        """Returns the seconds that an overdue stream waits for its next message, or
        zero when it must fail. The waits count across reads, and start again after each
        message. A wait counts once however late it ends, because a process that stood
        still could not read.
        """
        now = self._now()
        if self._waits is None:
            self._waits, self._wait_end = _GRACE_WAITS, now + _GRACE_WAIT
        elif now >= self._wait_end:
            self._waits, self._wait_end = self._waits - 1, now + _GRACE_WAIT
        return self._wait_end - now if self._waits > 0 else 0.0

    def heard(self) -> None:
        """Restarts the grace period after a data message arrives."""
        self._waits = None

    def unreachable(self) -> Unreachable:
        """Returns the error that a stalled stream raises."""
        return Unreachable(
            target=self._endpoint,
            message=f"stream received no keep-alive for {self._limit}s",
        )
