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
from datetime import datetime, timedelta
from fractions import Fraction
from typing import Any, Literal, NoReturn, TypeAlias, overload, override

import numpy as np
import pandas as pd
from pydantic import GetCoreSchemaHandler
from pydantic_core import core_schema

# The package, not rate: it imports this module.
from x import telem
from x.params import deprecate_positional
from x.telem.timestamp import (
    CrudeTimestamp,
    Timestamp,
    _exact_float,
    _int64,
    _operand_error,
    _reject_number,
    _timedelta64_nanoseconds,
    _timedelta_nanoseconds,
)


def _span_nanoseconds(value: CrudeTimeSpan) -> int:
    if isinstance(value, str):
        return int(value)
    if "pandas" in sys.modules and isinstance(value, pd.Timedelta):
        return int(value.value)
    if isinstance(value, timedelta):
        return _timedelta_nanoseconds(value)
    if isinstance(value, np.timedelta64):
        return _timedelta64_nanoseconds(value)
    if isinstance(value, (int, np.integer)):
        return int(value)
    if isinstance(value, telem.Rate):
        return int(value.period)
    if isinstance(value, (float, np.floating)):
        return int(value)
    raise TypeError(f"Cannot convert {type(value)} to TimeSpan")


def _span_operand(
    value: CrudeTimeSpan | np.integer | np.floating,
) -> int | float | Fraction:
    if isinstance(value, (float, np.floating)):
        return _exact_float(value)
    # np.timedelta64 is an np.integer, so it must convert by its unit first.
    if isinstance(value, np.timedelta64):
        return _timedelta64_nanoseconds(value)
    if isinstance(value, np.integer):
        return int(value)
    return _span_nanoseconds(value)


class TimeSpan(int):
    """TimeSpan represents a 64 bit nanosecond-precision duration. The TimeSpan
    constructor accepts a variety of different types and will attempt to convert them
    to a TimeSpan. The supported types are parsed as follows:

    * int - The number of nanoseconds.
    * np.int64 - The number of nanoseconds.
    * TimeSpan - Creates a copy of the TimeSpan.
    * Timestamp - The difference between the Timestamp and the Unix epoch
    * timedelta - The duration of the timedelta.
    * pandas.timedelta - The duration of the timedelta.
    * np.timedelta64 - The duration of the timedelta64.
    * Rate - The period of the rate, so 2 Hz is 500 milliseconds.
    * str - Parses a decimal string of nanoseconds.
    """

    def __new__(cls, value: CrudeTimeSpan) -> TimeSpan:
        return super().__new__(cls, _int64(_span_nanoseconds(value), "TimeSpan"))

    @classmethod
    def __get_pydantic_core_schema__(
        cls, source_type: Any, handler: GetCoreSchemaHandler
    ) -> core_schema.CoreSchema:
        return core_schema.no_info_after_validator_function(cls, handler(int))

    @classmethod
    def validate(cls, value: Any, *args: Any, **kwargs: Any) -> TimeSpan:
        return cls(value)

    @classmethod
    def since(cls, ts: CrudeTimestamp) -> TimeSpan:
        """:returns: a TimeSpan representing the amount of time elapsed since the given
        Timestamp."""
        return Timestamp.now().span(ts)

    @override
    def __repr__(self) -> str:
        return f"TimeSpan({super().__repr__()})"

    @override
    def __str__(self) -> str:
        tot_days = self.trunc(TimeSpan.DAY)
        tot_hours = self.trunc(TimeSpan.HOUR)
        tot_minutes = self.trunc(TimeSpan.MINUTE)
        tot_seconds = self.trunc(TimeSpan.SECOND)
        tot_millis = self.trunc(TimeSpan.MILLISECOND)
        tot_micros = self.trunc(TimeSpan.MICROSECOND)
        tot_nanos = self.trunc(TimeSpan.NANOSECOND)
        days = tot_days
        hours = tot_hours - tot_days
        minutes = tot_minutes - tot_hours
        seconds = tot_seconds - tot_minutes
        millis = tot_millis - tot_seconds
        micros = tot_micros - tot_millis
        nanos = tot_nanos - tot_micros

        v = ""
        if days != 0:
            v += f"{days.days_int}{TimeSpan.DAY_UNITS} "
        if hours != 0:
            v += f"{hours.hours_int}{TimeSpan.HOUR_UNITS} "
        if minutes != 0:
            v += f"{minutes.minutes_int}{TimeSpan.MINUTE_UNITS} "
        if seconds != 0:
            v += f"{seconds.seconds_int}{TimeSpan.SECOND_UNITS} "
        if millis != 0:
            v += f"{millis.milliseconds_int}{TimeSpan.MILLISECOND_UNITS} "
        if micros != 0:
            v += f"{micros.microseconds_int}{TimeSpan.MICROSECOND_UNITS} "
        if nanos != 0:
            v += f"{nanos.nanoseconds}{TimeSpan.NANOSECOND_UNITS}"
        return v.strip() or f"0{TimeSpan.SECOND_UNITS}"

    @staticmethod
    def from_seconds(span: CrudeTimeSpan) -> TimeSpan:
        """Converts a duration parameter that reads a bare number as seconds, such as a
        timeout. The TimeSpan constructor reads a bare number as nanoseconds instead. So
        do the spans of an iterator and the persist interval of a writer.
        """
        # np.timedelta64 is an np.integer, so it must convert by its unit first.
        if isinstance(span, (TimeSpan, Timestamp, np.timedelta64)):
            return TimeSpan(span)
        if isinstance(span, telem.Rate):
            return span.period
        if isinstance(span, (int, float, np.integer, np.floating)):
            return TimeSpan.SECOND * span
        return TimeSpan(span)

    @staticmethod
    def to_seconds(dur: CrudeTimeSpan | None) -> float | None:
        if dur is None:
            return None
        return TimeSpan.from_seconds(dur).seconds

    @property
    def rate(self) -> telem.Rate:
        """:returns: The rate of the TimeSpan as a Rate."""
        return telem.Rate(1 / self.seconds)

    @property
    def days(self) -> float:
        """:returns: The decimal number of days in the TimeSpan, including fractional
        days.
        """
        return float(self) / float(TimeSpan.DAY)

    @property
    def days_int(self) -> int:
        """:returns:  The integer number of days in the TimeSpan, NOT including
        fractional days.
        """
        return _div_toward_zero(int(self), int(TimeSpan.DAY))

    @property
    def hours(self) -> float:
        """:returns: The decimal number of hours in the TimeSpan, including fractional
        hours.
        """
        return float(self) / float(TimeSpan.HOUR)

    @property
    def hours_int(self) -> int:
        """:returns: The integer number of hours in the TimeSpan, NOT including
        fractional hours.
        """
        return _div_toward_zero(int(self), int(TimeSpan.HOUR))

    @property
    def minutes(self) -> float:
        """:returns: The decimal number of minutes in the TimeSpan, including fractional
        minutes.
        """
        return float(self) / float(TimeSpan.MINUTE)

    @property
    def minutes_int(self) -> int:
        """:returns: The integer number of minutes in the TimeSpan, NOT including
        fractional minutes.
        """
        return _div_toward_zero(int(self), int(TimeSpan.MINUTE))

    @property
    def seconds(self) -> float:
        """:returns: The decimal number of seconds in the TimeSpan, including fractional
        seconds.
        """
        return float(self) / float(TimeSpan.SECOND)

    @property
    def seconds_int(self) -> int:
        """:returns: The integer number of seconds in the TimeSpan, NOT including
        fractional seconds.
        """
        return _div_toward_zero(int(self), int(TimeSpan.SECOND))

    @property
    def milliseconds(self) -> float:
        """:returns: The decimal number of milliseconds in the TimeSpan, including the
        fractional milliseconds.
        """
        return float(self) / float(TimeSpan.MILLISECOND)

    @property
    def milliseconds_int(self) -> int:
        """:returns: The integer number of milliseconds in the TimeSpan, NOT including
        fractional milliseconds.
        """
        return _div_toward_zero(int(self), int(TimeSpan.MILLISECOND))

    @property
    def microseconds(self) -> float:
        """:returns: The decimal number of microseconds in the TimeSpan, including
        the fractional microseconds.
        """
        return float(self) / float(TimeSpan.MICROSECOND)

    @property
    def microseconds_int(self) -> int:
        """:returns: The integer number of microseconds in the TimeSpan, NOT including
        fractional microseconds.
        """
        return _div_toward_zero(int(self), int(TimeSpan.MICROSECOND))

    @property
    def nanoseconds(self) -> int:
        """:returns: The integer number of nanoseconds in the TimeSpan."""
        return int(self)

    def trunc(self, span: CrudeTimeSpan) -> TimeSpan:
        """Truncates the TimeSpan to an integer multiple of the given span, toward zero.

        For example,

        (TimeSpan.DAY + TimeSpan.HOUR + TimeSpan.SECOND).trunc(TimeSpan.DAY)

        would return

        TimeSpan.DAY

        :param span: The TimeSpan to truncate by.
        """
        step = int(TimeSpan(span))
        return TimeSpan(_div_toward_zero(int(self), step) * step)

    @property
    def timedelta(self) -> timedelta:
        """:returns: The TimeSpan represented as a datetime.timedelta."""
        return timedelta(seconds=self.seconds)

    # The int overloads keep the int signature, but a bare number raises TypeError. An
    # int 0 before a span is the one exception, so sum() works.
    @overload
    def __add__(self, rhs: Timestamp) -> Timestamp: ...
    @overload
    def __add__(self, rhs: TimeSpan) -> TimeSpan: ...
    @overload
    def __add__(self, rhs: int) -> int: ...
    @override
    def __add__(self, rhs: object) -> int:
        if isinstance(rhs, Timestamp):
            return Timestamp(int(self) + int(rhs))
        if isinstance(rhs, TimeSpan):
            return TimeSpan(int(self) + int(rhs))
        _reject_number("+", self, rhs)
        return NotImplemented

    @override
    def __radd__(self, lhs: int) -> TimeSpan:
        # sum() starts from the int 0. An empty sum() returns that int, so pass
        # TimeSpan(0) as the start when the iterable can be empty.
        if type(lhs) is int and lhs == 0:
            return self
        raise _operand_error("+", lhs, self)

    @overload
    def __sub__(self, rhs: Timestamp) -> NoReturn: ...
    @overload
    def __sub__(self, rhs: TimeSpan) -> TimeSpan: ...
    @overload
    def __sub__(self, rhs: int) -> int: ...
    @override
    def __sub__(self, rhs: object) -> int:
        if isinstance(rhs, TimeSpan):
            return TimeSpan(int(self) - int(rhs))
        _reject_number("-", self, rhs)
        return NotImplemented

    @override
    def __rsub__(self, lhs: int) -> NoReturn:
        raise _operand_error("-", lhs, self)

    @override
    def __mul__(self, rhs: float | np.integer | np.floating) -> TimeSpan:
        if isinstance(rhs, Timestamp):
            raise _operand_error("*", self, rhs)
        if isinstance(rhs, (int, np.integer)):
            return TimeSpan(int(self) * int(rhs))
        return TimeSpan(int(self) * float(rhs))

    # Pyright has no reflected-operand priority, so it types int * TimeSpan as int.
    @override
    def __rmul__(self, lhs: int | np.integer) -> TimeSpan:
        return self.__mul__(lhs)

    # Mypy and Pyright reject overloads that make TimeSpan / TimeSpan a float and
    # TimeSpan / number a TimeSpan, as TimeSpan is an int. These annotations follow int.
    @override
    def __truediv__(self, rhs: float | np.integer | np.floating) -> float:
        if isinstance(rhs, TimeSpan):
            return float(Fraction(int(self), int(rhs)))
        if isinstance(rhs, Timestamp):
            raise _operand_error("/", self, rhs)
        if isinstance(rhs, (int, np.integer)):
            return TimeSpan(_div_toward_zero(int(self), int(rhs)))
        return TimeSpan(int(Fraction(int(self)) / Fraction(float(rhs))))

    @override
    def __floordiv__(self, rhs: int | np.integer) -> int:
        if isinstance(rhs, TimeSpan):
            return int(self) // int(rhs)
        if isinstance(rhs, Timestamp):
            raise _operand_error("//", self, rhs)
        if isinstance(rhs, (int, np.integer)):
            return TimeSpan(int(self) // int(rhs))
        return NotImplemented

    @overload
    def __mod__(self, rhs: TimeSpan) -> TimeSpan: ...
    @overload
    def __mod__(self, rhs: int) -> int: ...
    @override
    def __mod__(self, rhs: object) -> int:
        if isinstance(rhs, TimeSpan):
            return TimeSpan(int(self) % int(rhs))
        _reject_number("%", self, rhs)
        return NotImplemented

    @override
    def __neg__(self) -> TimeSpan:
        return TimeSpan(-int(self))

    @override
    def __abs__(self) -> TimeSpan:
        return TimeSpan(abs(int(self)))

    # Omits np.timedelta64: its reflected comparisons return np.bool, not bool.
    @override
    def __gt__(self, rhs: _ComparableTimeSpan) -> bool:
        return int(self) > _span_operand(rhs)

    @override
    def __ge__(self, rhs: _ComparableTimeSpan) -> bool:
        return int(self) >= _span_operand(rhs)

    @override
    def __lt__(self, rhs: _ComparableTimeSpan) -> bool:
        return int(self) < _span_operand(rhs)

    @override
    def __le__(self, rhs: _ComparableTimeSpan) -> bool:
        return int(self) <= _span_operand(rhs)

    @override
    def __eq__(self, rhs: object) -> bool:
        if not isinstance(
            rhs, (int, float, np.integer, np.floating, timedelta, np.timedelta64)
        ):
            return NotImplemented
        return int(self) == _span_operand(rhs)

    @override
    def __ne__(self, rhs: object) -> bool:
        eq = self.__eq__(rhs)
        return eq if eq is NotImplemented else not eq

    @override
    def __hash__(self) -> int:
        return super().__hash__()

    NANOSECOND: TimeSpan
    """A nanosecond."""
    NANOSECOND_UNITS: TimeSpanUnits
    """The unit string for nanoseconds: 'ns'."""
    MICROSECOND: TimeSpan
    """A microsecond."""
    MICROSECOND_UNITS: TimeSpanUnits
    """The unit string for microseconds: 'us'."""
    MILLISECOND: TimeSpan
    """A millisecond."""
    MILLISECOND_UNITS: TimeSpanUnits
    """The unit string for milliseconds: 'ms'."""
    SECOND: TimeSpan
    """A second."""
    SECOND_UNITS: TimeSpanUnits
    """The unit string for seconds: 's'."""
    MINUTE: TimeSpan
    """A minute."""
    MINUTE_UNITS: TimeSpanUnits
    """The unit string for minutes: 'm'."""
    HOUR: TimeSpan
    """An hour."""
    HOUR_UNITS: TimeSpanUnits
    """The unit string for hours: 'h'."""
    DAY: TimeSpan
    """A day."""
    DAY_UNITS: TimeSpanUnits
    """The unit string for days: 'd'."""
    MAX: TimeSpan
    """The maximum possible value for a TimeSpan"""
    MIN: TimeSpan
    """The minimum possible value for a TimeSpan"""
    ZERO: TimeSpan
    """A zero-length TimeSpan."""
    UNITS: dict[TimeSpanUnits, TimeSpan]
    """A dictionary mapping unit string to its corresponding TimeSpan."""


TimeSpan.NANOSECOND = TimeSpan(1)
TimeSpan.NANOSECOND_UNITS = "ns"
TimeSpan.MICROSECOND = TimeSpan(1000) * TimeSpan.NANOSECOND
TimeSpan.MICROSECOND_UNITS = "us"
TimeSpan.MILLISECOND = TimeSpan(1000) * TimeSpan.MICROSECOND
TimeSpan.MILLISECOND_UNITS = "ms"
TimeSpan.SECOND = TimeSpan(1000) * TimeSpan.MILLISECOND
TimeSpan.SECOND_UNITS = "s"
TimeSpan.MINUTE = TimeSpan(60) * TimeSpan.SECOND
TimeSpan.MINUTE_UNITS = "m"
TimeSpan.HOUR = TimeSpan(60) * TimeSpan.MINUTE
TimeSpan.HOUR_UNITS = "h"
TimeSpan.DAY = TimeSpan.HOUR * 24
TimeSpan.DAY_UNITS = "d"
TimeSpan.MAX = TimeSpan(2**63 - 1)
TimeSpan.MIN = TimeSpan(0)
TimeSpan.ZERO = TimeSpan(0)
TimeSpan.UNITS = {
    TimeSpan.NANOSECOND_UNITS: TimeSpan.NANOSECOND,
    TimeSpan.MICROSECOND_UNITS: TimeSpan.MICROSECOND,
    TimeSpan.MILLISECOND_UNITS: TimeSpan.MILLISECOND,
    TimeSpan.SECOND_UNITS: TimeSpan.SECOND,
    TimeSpan.MINUTE_UNITS: TimeSpan.MINUTE,
    TimeSpan.HOUR_UNITS: TimeSpan.HOUR,
    TimeSpan.DAY_UNITS: TimeSpan.DAY,
}


def _div_toward_zero(a: int, b: int) -> int:
    """Divides integers exactly, truncating toward zero like int(a / b)."""
    q = abs(a) // abs(b)
    return q if (a < 0) == (b < 0) else -q


TimeSpanUnits = Literal["ns", "us", "ms", "s", "m", "h", "d", "iso"]


@deprecate_positional("_from", "to")
def convert_time_units(
    data: np.ndarray, *, _from: TimeSpanUnits, to: TimeSpanUnits
) -> np.ndarray:
    """Converts the data from one time unit to another.

    :param data: the numpy array to convert.
    :param _from: the units of the data
    :param to: the units to convert to
    :returns: the data in the new units
    """
    if _from == "iso":
        data = np.array(
            [Timestamp(datetime.fromisoformat(v)) for v in data], dtype=np.int64
        )
        f = TimeSpan.NANOSECOND
    else:
        f = TimeSpan.UNITS.get(_from, TimeSpan.ZERO)
    if f == 0:
        raise ValueError(f"Invalid input time unit {_from}")
    t = TimeSpan.UNITS.get(to, TimeSpan.ZERO)
    if t == 0:
        raise ValueError(f"Invalid output time unit {to}")

    if to == TimeSpan.NANOSECOND_UNITS and np.issubdtype(data.dtype, np.integer):
        nanoseconds: np.ndarray = data.astype(np.int64) * int(f)
        return nanoseconds
    converted: np.ndarray = data * f / t
    if to == TimeSpan.SECOND_UNITS:
        return converted.astype(np.float64)
    if to == TimeSpan.NANOSECOND_UNITS:
        return converted.astype(np.int64)
    return converted


# A lazy alias, as Rate does not exist yet when this module loads.
type CrudeTimeSpan = (
    int | float | TimeSpan | Timestamp | telem.Rate | timedelta | np.timedelta64 | str
)
_ComparableTimeSpan: TypeAlias = int | float | timedelta
