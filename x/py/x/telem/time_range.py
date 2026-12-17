#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Mapping
from typing import Any, ClassVar, override

from pydantic import BaseModel, ConfigDict

from x.params import deprecate_positional
from x.telem.time_span import CrudeTimeSpan, TimeSpan
from x.telem.timestamp import CrudeTimestamp, Timestamp


class TimeRange(BaseModel):
    """TimeRange is a range of time marked by a start and end Timestamp. A TimeRange
    is start inclusive and end exclusive.
    """

    model_config = ConfigDict(frozen=True)

    start: Timestamp
    """The starting Timestamp of the TimeRange.

    This value is not guaranteed to be before or equal to the ending value. To ensure
    that this is the case, call TimeRange.make_valid().

    In most cases, operations should treat start as inclusive.
    """
    end: Timestamp
    """The ending Timestamp of the TimeRange.

    This value is not guaranteed to be after or equal to the starting value. To ensure
    that this is the case, call TimeRange.make_valid().

    In most cases, operations should treat end as exclusive.
    """

    def __init__(
        self,
        start: CrudeTimestamp | CrudeTimeRange,
        end: CrudeTimestamp | None = None,
        *args: Any,
        **kwargs: Any,
    ):
        """:param start: The start Timestamp, or a whole CrudeTimeRange: a TimeRange, a
            (start, end) tuple, or a mapping with start and end keys.
        :param end: The end Timestamp. Defaults to start when start is a Timestamp.
        """
        s: CrudeTimestamp
        e: CrudeTimestamp
        if isinstance(start, TimeRange):
            s, e = start.start, start.end
        elif isinstance(start, tuple):
            s, e = start
        elif isinstance(start, Mapping):
            s, e = start["start"], start["end"]
        else:
            s = start
            e = start if end is None else end
        super().__init__(start=Timestamp(s), end=Timestamp(e))

    @property
    def span(self) -> TimeSpan:
        """:returns: the TimeSpan between the start and end Timestamps of the
        TimeRange.
        """
        return TimeSpan(self.end - self.start)

    def make_valid(self) -> TimeRange:
        """:returns: A copy of the Time Range with its start and end swapped if the
        TimeRange is invalid (i.e. its start is after its end). Otherwise, returns the
        TimeRange itself.
        """
        return self.swap() if not self.valid else self

    def clamp(self, bound: CrudeTimeRange) -> TimeRange:
        """Clamps a copy of the TimeRange and returns it, restricting its start and end
        to within the given bound TimeRange. The clamping is performed in a manner such
        that bound.contains(clamped) is guaranteed to return True.

        :param bound: The TimeRange to clamp by.
        :returns: The clamped TimeRange.
        """
        bound = TimeRange(bound)
        start, end = self.start, self.end
        if bound.start.after(self.start):
            start = bound.start
        if bound.start.after(self.end):
            end = bound.start
        if bound.end.before(self.end):
            end = bound.end
        if bound.end.before(self.start):
            start = bound.end
        return TimeRange(start, end)

    def contains(self, value: CrudeTimeRange | CrudeTimestamp) -> bool:
        """Checks if the TimeRange contains the given TimeRange or Timestamp. If
        value is a TimeRange, it is considered contained if value's start is after or
        equal to the TimeRange start and value's end is before or equal to the TimeRange
        end. This means that two equal time ranges contain each other.

        If the value is a Timestamp, it is considered contained if value is after
        or equal to the TimeRange start and value is STRICTLY before the TimeRange end.

        :param value: The TimeRange or Timestamp to check.
        """
        if isinstance(value, (TimeRange, tuple, Mapping)):
            tr = TimeRange(value)
            return tr.start.after_eq(self.start) and tr.end.before_eq(self.end)
        pv = Timestamp(value)
        return pv.after_eq(self.start) and pv.before(self.end)

    @deprecate_positional("delta")
    def overlaps_with(self, tr: CrudeTimeRange, *, delta: CrudeTimeSpan = 0) -> bool:
        """:returns: True if the time ranges share at least delta of time. Ranges that
        only touch at a boundary do not overlap.
        :param tr: The time range to compare against.
        :param delta: The minimum shared span. Defaults to zero.
        """
        other = TimeRange(tr).make_valid()
        rng = self.make_valid()
        if rng == other:
            return rng.span >= TimeSpan(delta)
        if other.end == rng.start or rng.end == other.start:
            return False
        start = max(rng.start, other.start)
        end = min(rng.end, other.end)
        if end < start:
            return False
        return TimeSpan(int(end) - int(start)) >= TimeSpan(delta)

    def swap(self) -> TimeRange:
        """:returns: A new TimeRange with the start and end values swapped, which may be
        invalid.
        """
        return TimeRange(start=self.end, end=self.start)

    @override
    def copy(self, *args: Any, **kwargs: Any) -> TimeRange:
        """:returns: A copy of the time range."""
        return TimeRange(start=self.start, end=self.end)

    @property
    def valid(self) -> bool:
        """:returns: True if the TimeRange start is before or equal to the TimeRange
        end.
        """
        return self.span >= TimeSpan.ZERO

    @property
    def is_open_ended(self) -> bool:
        """:returns: True if the TimeRange end is Timestamp.MAX."""
        return self.end.is_max

    @override
    def __str__(self) -> str:
        return str(self.start) + " - " + str(self.end)

    @override
    def __eq__(self, rhs: object) -> bool:
        if not isinstance(rhs, TimeRange):
            return False
        return self.start == rhs.start and self.end == rhs.end

    @override
    def __hash__(self) -> int:
        return hash((self.start, self.end))

    MAX: ClassVar[TimeRange]
    """The maximum possible TimeRange, starting at Timestamp.MIN and ending at
    Timestamp.MAX.
    """
    MIN: ClassVar[TimeRange]
    """The minimum possible TimeRange, starting at Timestamp.MAX and ending at
    Timestamp.MIN. This TimeRange is invalid.
    """
    ZERO: ClassVar[TimeRange]
    """A TimeRange starting and ending at the unix epoch in UTC (Timestamp.ZERO)."""


TimeRange.MAX = TimeRange(Timestamp.MIN, Timestamp.MAX)
TimeRange.MIN = TimeRange(Timestamp.MAX, Timestamp.MIN)
TimeRange.ZERO = TimeRange(0, 0)


type CrudeTimeRange = (
    TimeRange | tuple[CrudeTimestamp, CrudeTimestamp] | Mapping[str, CrudeTimestamp]
)
"""A TimeRange, a (start, end) tuple, or a mapping with start and end keys."""
