#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import math

import pytest
from pydantic import TypeAdapter, ValidationError

from x import curve, spatial


class TestCurve:
    """Tests for the constructors of curves."""

    def test_linear(self) -> None:
        """Should create a linear curve that leaves a reading as it is by default."""
        assert curve.linear() == curve.LinearCurve(slope=1, offset=0)
        assert curve.linear(125, -62.5) == curve.LinearCurve(slope=125, offset=-62.5)

    def test_map(self) -> None:
        """Should create a map curve from two pairs."""
        assert curve.map((0.5, 4.5), (0, 500)) == curve.MapCurve(
            pre_scaled=spatial.ClosedBounds(lower=0.5, upper=4.5),
            scaled=spatial.Endpoints(lower=0, upper=500),
        )

    def test_map_falling(self) -> None:
        """Should let the value fall as the reading rises."""
        assert curve.map((0, 10), (500, 0)).scaled.lower == 500

    def test_map_same_reading(self) -> None:
        """Should refuse two points with one reading."""
        with pytest.raises(ValidationError):
            curve.map((1, 1), (0, 500))

    def test_table(self) -> None:
        """Should create a table curve from its points."""
        assert curve.table([(0, 0), (1, 20), (2, 50)]).breakpoints == [
            curve.Breakpoint(pre_scaled=0, scaled=0),
            curve.Breakpoint(pre_scaled=1, scaled=20),
            curve.Breakpoint(pre_scaled=2, scaled=50),
        ]

    @pytest.mark.parametrize("points", [[(0, 0)], [(0, 0), (0, 1)], [(1, 0), (0, 1)]])
    def test_table_bad_points(self, points: list[tuple[float, float]]) -> None:
        """Should refuse one point, and readings that do not increase."""
        with pytest.raises(ValidationError):
            curve.table(points)

    def test_polynomial(self) -> None:
        """Should create a polynomial curve from its coefficients."""
        assert curve.polynomial((1, 2, 3)).coeffs == [1, 2, 3]
        with pytest.raises(ValidationError):
            curve.polynomial([])

    @pytest.mark.parametrize("bad", [math.nan, math.inf, -math.inf])
    def test_not_finite(self, bad: float) -> None:
        """Should refuse a number that JSON cannot hold in each kind of curve."""
        for create in (
            lambda: curve.linear(bad),
            lambda: curve.map((0, bad), (0, 1)),
            lambda: curve.map((0, 1), (0, bad)),
            lambda: curve.table([(0, 0), (1, bad)]),
            lambda: curve.polynomial([0, bad]),
        ):
            with pytest.raises(ValidationError):
                create()

    @pytest.mark.parametrize(
        "c",
        [
            curve.linear(2, 3),
            curve.map((0, 1), (1, 0)),
            curve.table([(0, 0), (1, 1)]),
            curve.polynomial([1]),
        ],
    )
    def test_round_trip(self, c: curve.Curve) -> None:
        """Should read each kind back from its JSON form."""
        adapter: TypeAdapter[curve.Curve] = TypeAdapter(curve.Curve)
        assert adapter.validate_json(adapter.dump_json(c)) == c
