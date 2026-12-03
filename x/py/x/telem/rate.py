#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from fractions import Fraction
from typing import Any, NoReturn, TypeAlias, overload, override

import numpy as np
from pydantic import GetCoreSchemaHandler
from pydantic_core import core_schema

from x.exceptions import ContiguityError
from x.params import deprecate_positional
from x.telem.density import Density
from x.telem.size import Size
from x.telem.time_span import CrudeTimeSpan, TimeSpan
from x.telem.timestamp import _operand_error, _reject_number


class Rate(float):
    """Rate represents a data rate measured in Hz."""

    def __new__(cls, value: CrudeRate) -> Rate:
        if isinstance(value, TimeSpan):
            return super().__new__(cls, 1 / value.seconds)
        if isinstance(value, (int, float, np.integer, np.floating)):
            return super().__new__(cls, float(value))
        raise TypeError(f"Cannot convert {type(value)} to Rate")

    @classmethod
    def __get_pydantic_core_schema__(
        cls, source_type: Any, handler: GetCoreSchemaHandler
    ) -> core_schema.CoreSchema:
        """Implemented for pydantic validation. Should not be used externally."""
        return core_schema.no_info_after_validator_function(cls, handler(float))

    @classmethod
    def validate(cls, v: Any, *args: Any, **kwargs: Any) -> Rate:
        """Implemented for pydantic validation. Should not be used externally."""
        return cls(v)

    @property
    def period(self) -> TimeSpan:
        """:returns: the period of the rate as a TimeSpan"""
        return TimeSpan(int(1 / self * float(TimeSpan.SECOND)))

    def sample_count(self, time_span: CrudeTimeSpan) -> int:
        """:returns: the number of samples in the given TimeSpan at this rate"""
        rate = Fraction(repr(float(self)))
        return int(Fraction(int(TimeSpan(time_span)), int(TimeSpan.SECOND)) * rate)

    @deprecate_positional("density")
    def byte_size(self, time_span: CrudeTimeSpan, *, density: Density) -> Size:
        """:returns: the amount of bytes occupied by the given TimeSpan at this rate
        and the given sample density.

        :param time_span: TimeSpan - A crude TimeSpan representing the size of the
        data set in time.
        :param density: Density - The sample density of the data.
        """
        return Size(self.sample_count(time_span) * int(density))

    def span(self, sample_count: int) -> TimeSpan:
        """:returns: the TimeSpan that corresponds to the given number of samples at
        this rate."""
        # repr gives the shortest decimal that round-trips, so Rate(0.1) is 1/10 and
        # not the binary float just below it.
        rate = Fraction(repr(float(self)))
        return TimeSpan(int(Fraction(sample_count * int(TimeSpan.SECOND)) / rate))

    @deprecate_positional("density")
    def size_span(self, size: Size, *, density: Density) -> TimeSpan:
        """:returns: the TimeSpan that corresponds to the given number of bytes at this
        rate and the given sample density."""
        if size % density != 0:
            raise ContiguityError(f"Size {size} is not a multiple of density {density}")
        return self.span(int(size / density))

    @override
    def __str__(self) -> str:
        if self < 1:
            return f"{self.period} per cycle"
        return f"{round(self, 2)} Hz"

    @override
    def __repr__(self) -> str:
        return f"Rate({super().__repr__()} Hz)"

    # The float overloads keep the float signature, but a bare number raises TypeError.
    # An int 0 before a rate is the one exception, so sum() works.
    @overload
    def __add__(self, rhs: Rate) -> Rate: ...
    @overload
    def __add__(self, rhs: float) -> float: ...
    @override
    def __add__(self, rhs: object) -> float:
        if isinstance(rhs, Rate):
            return Rate(float(self) + float(rhs))
        _reject_number("+", self, rhs)
        return NotImplemented

    @override
    def __radd__(self, lhs: float) -> Rate:
        # sum() starts from the int 0. An empty sum() returns that int, so pass
        # Rate(0) as the start when the iterable can be empty.
        if type(lhs) is int and lhs == 0:
            return self
        raise _operand_error("+", lhs, self)

    @overload
    def __sub__(self, rhs: Rate) -> Rate: ...
    @overload
    def __sub__(self, rhs: float) -> float: ...
    @override
    def __sub__(self, rhs: object) -> float:
        if isinstance(rhs, Rate):
            return Rate(float(self) - float(rhs))
        _reject_number("-", self, rhs)
        return NotImplemented

    @override
    def __rsub__(self, lhs: float) -> NoReturn:
        raise _operand_error("-", lhs, self)

    @override
    def __mul__(self, rhs: CrudeRate) -> Rate:
        return Rate(super().__mul__(Rate(rhs)))

    @override
    def __rmul__(self, lhs: float) -> Rate:
        return Rate(float(lhs) * float(self))

    HZ: Rate
    """One Hz."""
    KHZ: Rate
    """One kHz"""
    MHZ: Rate
    """One MHz"""


Rate.HZ = Rate(1)
Rate.KHZ = Rate(1000) * Rate.HZ
Rate.MHZ = Rate(1000) * Rate.KHZ


CrudeRate: TypeAlias = int | float | np.integer | np.floating | TimeSpan | Rate
