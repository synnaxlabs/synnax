#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

# On Python 3.15 and later, pandas loads on first use. Older versions ignore this.
__lazy_modules__ = ["pandas"]

import sys
from datetime import UTC, datetime, timedelta, tzinfo
from fractions import Fraction
from time import time_ns
from typing import Any, NoReturn, overload, override

import numpy as np
import pandas as pd
from pydantic import GetCoreSchemaHandler
from pydantic_core import core_schema

# The package, not time_span and time_range: they import this module.
from x import telem

_EPOCH = datetime(1970, 1, 1, tzinfo=UTC)

# Before Python 3.15, Windows cannot convert a time before 1970 to local time
# (gh-80620). The calendar repeats every 400 years, so the local offset comes from the
# same time 400 years later, where Windows applies its current rules.
_NO_LOCAL_BEFORE_EPOCH = sys.platform == "win32" and sys.version_info < (3, 15)
_CALENDAR_CYCLE = timedelta(days=146_097)


def _to_local(value: datetime) -> datetime:
    """Converts an aware datetime to the local time zone, or gives a naive datetime
    the local time zone.
    """
    if not _NO_LOCAL_BEFORE_EPOCH or value.year > 1970:
        return value.astimezone()
    return (value + _CALENDAR_CYCLE).astimezone() - _CALENDAR_CYCLE


def _timedelta_nanoseconds(delta: timedelta) -> int:
    return (
        (delta.days * 86_400 + delta.seconds) * 1_000_000 + delta.microseconds
    ) * 1_000


_TIMEDELTA64_UNIT_NANOSECONDS = {
    "W": 604_800 * 10**9,
    "D": 86_400 * 10**9,
    "h": 3_600 * 10**9,
    "m": 60 * 10**9,
    "s": 10**9,
    "ms": 10**6,
    "us": 10**3,
    "ns": 1,
}


def _timedelta64_nanoseconds(delta: np.timedelta64) -> int:
    if np.isnat(delta):
        raise ValueError("Cannot convert NaT to TimeSpan")
    unit, count = np.datetime_data(delta.dtype)
    if unit not in _TIMEDELTA64_UNIT_NANOSECONDS:
        return int(delta.astype("timedelta64[ns]").astype(np.int64))
    return int(delta.astype(np.int64)) * count * _TIMEDELTA64_UNIT_NANOSECONDS[unit]


def _int64(value: int, name: str) -> int:
    if not -(2**63) <= value < 2**63:
        raise ValueError(f"{value} does not fit in a 64-bit {name}")
    return value


def _stamp_nanoseconds(value: CrudeTimestamp) -> int:
    if isinstance(value, str):
        return int(value)
    # A value cannot be a pandas object while pandas is not loaded, and the check
    # keeps pandas unloaded.
    if "pandas" in sys.modules and isinstance(value, pd.Timestamp):
        return int(value.value)
    if isinstance(value, datetime):
        if value.utcoffset() is None:
            value = _to_local(value)
        return _timedelta_nanoseconds(value - _EPOCH)
    if isinstance(value, timedelta):
        return _timedelta_nanoseconds(value)
    if isinstance(value, np.datetime64):
        if np.isnat(value):
            raise ValueError("Cannot convert NaT to Timestamp")
        return int(pd.Timestamp(value).value)
    if isinstance(value, (int, float, np.integer, np.floating)):
        return int(value)
    raise TypeError(f"Cannot convert {type(value)} to Timestamp")


def _exact_float(value: float | np.floating) -> float | Fraction:
    """Converts a float to a value that compares with an int as the float does,
    without truncating it to nanoseconds or rounding a wider NumPy float.
    """
    if isinstance(value, float) or not np.isfinite(value):
        return float(value)
    # A long double holds every NumPy float exactly.
    return Fraction(*np.longdouble(value).as_integer_ratio())


def _stamp_operand(
    value: CrudeTimestamp | float | np.integer | np.floating | np.timedelta64,
) -> int | float | Fraction:
    if isinstance(value, (float, np.floating)):
        return _exact_float(value)
    # np.timedelta64 is an np.integer, so it must convert by its unit first.
    if isinstance(value, np.timedelta64):
        return _timedelta64_nanoseconds(value)
    if isinstance(value, np.integer):
        return int(value)
    return _stamp_nanoseconds(value)


def _operand_error(op: str, lhs: object, rhs: object) -> TypeError:
    return TypeError(
        f"unsupported operand type(s) for {op}: '{type(lhs).__name__}' and "
        f"'{type(rhs).__name__}'"
    )


def _reject_number(op: str, lhs: object, rhs: object) -> None:
    """Raises for a bare number, as int and float would otherwise take it as their
    own.
    """
    if isinstance(rhs, (int, float, np.number)):
        raise _operand_error(op, lhs, rhs)


class Timestamp(int):
    """Timestamp represents a 64 bit nanosecond-precision UTC timestamp. The Timestamp
    constructor accepts a variety of types and will attempt to convert them to a
    Timestamp. The following types are supported:

    * Timestamp - Returns a copy of the Timestamp.
    * TimeSpan - Treats the TimeSpan as a duration since the Unix epoch in UTC.
    * pd.Timestamp - Converts the pandas Timestamp to a Timestamp. If the timestamp is
        not timezone aware, it is assumed to be in UTC.
    * datetime - Converts the datetime to a Timestamp.  If the datetime is not timezone
        aware, it is assumed to be in the local timezone.
    * timedelta - Treats the timedelta as a duration since the Unix epoch in UTC.
    * np.datetime64 - Treats the datetime64 as a duration since the Unix epoch in UTC.
    * int - Treats the int as a nanosecond duration since the Unix epoch in UTC.
    * str - Parses a decimal string of nanoseconds since the Unix epoch in UTC.
    """

    def __new__(cls, value: CrudeTimestamp) -> Timestamp:
        if isinstance(value, Timestamp):
            return value
        return super().__new__(cls, _int64(_stamp_nanoseconds(value), "Timestamp"))

    @classmethod
    def __get_pydantic_core_schema__(
        cls, source_type: Any, handler: GetCoreSchemaHandler
    ) -> core_schema.CoreSchema:
        return core_schema.no_info_after_validator_function(cls, handler(int))

    @classmethod
    def validate(cls, value: Any, *args: Any, **kwargs: Any) -> Timestamp:
        return cls(value)

    @classmethod
    def now(cls) -> Timestamp:
        """:returns: the current time as a Timestamp."""
        return Timestamp(time_ns())

    @classmethod
    def since(cls, ts: CrudeTimestamp) -> telem.TimeSpan:
        """:returns: a TimeSpan representing the amount of time elapsed since the given
        Timestamp."""
        return Timestamp.now().span(ts)

    def trunc(self, span: telem.CrudeTimeSpan) -> Timestamp:
        """Truncates the Timestamp toward zero to a multiple of the given span.

        For example,

        (Timestamp(0) + TimeSpan.DAY + TimeSpan.HOUR).trunc(TimeSpan.DAY)

        would return

        Timestamp(0) + TimeSpan.DAY

        :param span: The TimeSpan to truncate by.
        """
        return Timestamp(telem.TimeSpan(self).trunc(span))

    def span(self, other: CrudeTimestamp) -> telem.TimeSpan:
        """:returns: The TimeSpan between two timestamps. This span is guaranteed to be
        positive.
        """
        return telem.TimeRange(self, other).make_valid().span

    def datetime(self, tz: tzinfo | None = None) -> datetime:
        """:returns: The Timestamp represented as a timezone aware datetime object.
        :param tz: The timezone to use for the datetime. If not provided, the local
        timezone is used.
        """
        # Rounds to the nearest microsecond, ties to even, as datetime does.
        us, ns = divmod(int(self), 1_000)
        us += ns > 500 or (ns == 500 and us % 2 == 1)
        utc = _EPOCH + timedelta(microseconds=us)
        return _to_local(utc) if tz is None else utc.astimezone(tz)

    @property
    def is_max(self) -> bool:
        """:returns: True if the Timestamp is Timestamp.MAX."""
        return int(self) == int(Timestamp.MAX)

    def after(self, ts: CrudeTimestamp) -> bool:
        """:returns: True if the Timestamp is strictly after the given Timestamp.
        :param ts: The Timestamp to compare to.

        """
        return int(self) > _stamp_operand(ts)

    def after_eq(self, ts: CrudeTimestamp) -> bool:
        """:returns: True if the Timestamp is after or equal to the given Timestamp.
        :param ts: The Timestamp to compare to.
        """
        return int(self) >= _stamp_operand(ts)

    def before(self, ts: CrudeTimestamp) -> bool:
        """:returns: True if the Timestamp is strictly before the given Timestamp.
        :param ts: The Timestamp to compare to.
        """
        return int(self) < _stamp_operand(ts)

    def before_eq(self, ts: CrudeTimestamp) -> bool:
        """:returns: True if the Timestamp is before or equal to the given Timestamp.
        :param ts: The Timestamp to compare to.
        """
        return int(self) <= _stamp_operand(ts)

    def span_range(self, span: telem.CrudeTimeSpan) -> telem.TimeRange:
        """:returns: A TimeRange that spans the given TimeSpan
        :param span: The TimeSpan.
        """
        return telem.TimeRange(self, self + telem.TimeSpan(span)).make_valid()

    def range(self, ts: CrudeTimestamp) -> telem.TimeRange:
        """:returns: A new TimeRange spanning the Timestamp and provided Timestamp. This
        TimeRange is guaranteed to be valid i.e. start before or equal to end.
        :param ts: The second time stamp
        """
        return telem.TimeRange(self, Timestamp(ts)).make_valid()

    # The int overloads keep the int signature, but a bare number raises TypeError.
    @overload
    def __add__(self, rhs: Timestamp) -> NoReturn: ...
    @overload
    def __add__(self, rhs: telem.TimeSpan) -> Timestamp: ...
    @overload
    def __add__(self, rhs: int) -> int: ...
    @override
    def __add__(self, rhs: object) -> int:
        if isinstance(rhs, telem.TimeSpan):
            return Timestamp(int(self) + int(rhs))
        _reject_number("+", self, rhs)
        return NotImplemented

    @override
    def __radd__(self, lhs: int) -> NoReturn:
        raise _operand_error("+", lhs, self)

    @overload
    def __sub__(self, rhs: Timestamp) -> telem.TimeSpan: ...
    @overload
    def __sub__(self, rhs: telem.TimeSpan) -> Timestamp: ...
    @overload
    def __sub__(self, rhs: int) -> int: ...
    @override
    def __sub__(self, rhs: object) -> int:
        if isinstance(rhs, Timestamp):
            return telem.TimeSpan(int(self) - int(rhs))
        if isinstance(rhs, telem.TimeSpan):
            return Timestamp(int(self) - int(rhs))
        _reject_number("-", self, rhs)
        return NotImplemented

    @override
    def __rsub__(self, lhs: int) -> NoReturn:
        raise _operand_error("-", lhs, self)

    @override
    def __mul__(self, rhs: int) -> NoReturn:
        raise _operand_error("*", self, rhs)

    @override
    def __rmul__(self, lhs: int) -> NoReturn:
        raise _operand_error("*", lhs, self)

    @override
    def __neg__(self) -> NoReturn:
        raise TypeError("bad operand type for unary -: 'Timestamp'")

    @override
    def __lt__(self, rhs: CrudeTimestamp) -> bool:
        return self.before(rhs)

    @override
    def __le__(self, rhs: CrudeTimestamp) -> bool:
        return self.before_eq(rhs)

    @override
    def __ge__(self, rhs: CrudeTimestamp) -> bool:
        return self.after_eq(rhs)

    @override
    def __gt__(self, rhs: CrudeTimestamp) -> bool:
        return self.after(rhs)

    @override
    def __eq__(self, rhs: object) -> bool:
        if not isinstance(
            rhs,
            (int, float, np.integer, np.floating, datetime, timedelta, np.datetime64),
        ):
            return False
        return int(self) == _stamp_operand(rhs)

    @override
    def __ne__(self, rhs: object) -> bool:
        return not self == rhs

    @override
    def __hash__(self) -> int:
        return super().__hash__()

    @override
    def __str__(self) -> str:
        return self.datetime().isoformat()

    MIN: Timestamp
    """The minimum possible value of a Timestamp"""
    MAX: Timestamp
    """The maximum possible value of a Timestamp"""
    ZERO: Timestamp


Timestamp.MIN = Timestamp(0)
Timestamp.ZERO = Timestamp.MIN
Timestamp.MAX = Timestamp(2**63 - 1)


# A lazy alias, as TimeSpan does not exist yet when this module loads.
type CrudeTimestamp = (
    int
    | Timestamp
    | telem.TimeSpan
    | datetime
    | timedelta
    | np.datetime64
    | np.int64
    | str
)


def seconds_linspace(start: int, *, count: int) -> list[Timestamp]:
    """Generates count Timestamps one second apart, starting start seconds after the
    Unix epoch."""
    return [Timestamp(telem.TimeSpan.SECOND * (start + i)) for i in range(count)]


TimeStamp = Timestamp
"""Deprecated: use Timestamp. v0.64 removes it."""

CrudeTimeStamp = CrudeTimestamp
"""Deprecated: use CrudeTimestamp. v0.64 removes it."""
