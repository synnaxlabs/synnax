#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Callable

from x.telem.time_span import CrudeTimeSpan, TimeSpan
from x.telem.timestamp import CrudeTimestamp, Timestamp


class ClockSkewCalculator:
    """Calculates and tracks clock skew between two systems using a midpoint
    synchronization algorithm.
    """

    def __init__(self, now: Callable[[], CrudeTimestamp] | None = None) -> None:
        self._now: Callable[[], CrudeTimestamp] = now or Timestamp.now
        self._local_start_t = Timestamp(0)
        self._last_skew = TimeSpan(0)
        self._last_round_trip = TimeSpan(0)

    def start(self) -> None:
        self._local_start_t = Timestamp(self._now())

    def end(self, remote_midpoint_t: CrudeTimestamp) -> None:
        local_end_t = Timestamp(self._now())
        start = int(self._local_start_t)
        end = int(local_end_t)
        local_mid = start + (end - start) // 2
        skew = local_mid - int(Timestamp(remote_midpoint_t))
        self._last_skew = TimeSpan(skew)
        self._last_round_trip = TimeSpan(end - start)

    @property
    def skew(self) -> TimeSpan:
        return self._last_skew

    @property
    def round_trip(self) -> TimeSpan:
        """The round trip of the most recent measurement. The skew is off by at most
        half of it."""
        return self._last_round_trip

    def exceeds(self, threshold: CrudeTimeSpan) -> bool:
        return abs(self.skew) > TimeSpan(threshold)
