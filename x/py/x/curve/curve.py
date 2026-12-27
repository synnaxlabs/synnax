#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence

from x import spatial
from x.curve.types_gen import (
    Breakpoint,
    LinearCurve,
    MapCurve,
    PolynomialCurve,
    TableCurve,
)


def linear(slope: float = 1, offset: float = 0) -> LinearCurve:
    """Creates a curve that multiplies a reading by a slope and adds an offset.

    :param slope: The multiplier of the reading.
    :param offset: The number added to the product.
    """
    return LinearCurve(slope=slope, offset=offset)


def map(pre_scaled: tuple[float, float], scaled: tuple[float, float]) -> MapCurve:
    """Creates the straight line through two points. The line goes on past both points.

    :param pre_scaled: The reading at each point, the lower one first.
    :param scaled: The value at each point, in the same order.
    :raises ValueError: If the first reading is not below the second.
    """
    return MapCurve(
        pre_scaled=spatial.ClosedBounds(lower=pre_scaled[0], upper=pre_scaled[1]),
        scaled=spatial.Endpoints(lower=scaled[0], upper=scaled[1]),
    )


def table(points: Sequence[tuple[float, float]]) -> TableCurve:
    """Creates a curve that draws a straight line between each two points. A reading
    outside the table gives the first or the last value.

    :param points: Each reading and its value, in increasing order of reading.
    :raises ValueError: If there are fewer than two points, or if a reading is not above
        the one before it.
    """
    return TableCurve(
        breakpoints=[Breakpoint(pre_scaled=r, scaled=v) for r, v in points]
    )


def polynomial(coeffs: Sequence[float]) -> PolynomialCurve:
    """Creates a polynomial curve.

    :param coeffs: The coefficients from the constant term up, so that index i holds the
        coefficient of x^i.
    :raises ValueError: If there are no coefficients.
    """
    return PolynomialCurve(coeffs=list(coeffs))
