#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from x.telem import TimeSpan, Timestamp
from x.telem.clock_skew import ClockSkewCalculator


def _measure(calc: ClockSkewCalculator, clock: list[Timestamp], remote: int) -> None:
    """Measures the skew of a round trip from 0s to 10s on clock, in which the remote
    midpoint is remote seconds."""
    clock[0] = Timestamp(0)
    calc.start()
    clock[0] = Timestamp(TimeSpan.SECOND * 10)
    calc.end(Timestamp(TimeSpan.SECOND * remote))


def _create_calculator() -> tuple[ClockSkewCalculator, list[Timestamp]]:
    """Creates a calculator that reads the time from the returned clock."""
    clock = [Timestamp(0)]
    return ClockSkewCalculator(now=lambda: clock[0]), clock


class TestClockSkewCalculator:
    def test_single_measurement(self) -> None:
        calc, clock = _create_calculator()
        # Remote midpoint is 3s, local midpoint is 5s, so skew is 2s
        _measure(calc, clock, 3)
        assert calc.skew == TimeSpan.SECOND * 2
        assert calc.round_trip == TimeSpan.SECOND * 10
        assert calc.exceeds(TimeSpan.SECOND) is True
        assert calc.exceeds(TimeSpan.SECOND * 3) is False

    def test_zero_skew(self) -> None:
        calc, clock = _create_calculator()
        # Remote midpoint matches local midpoint at 5s
        _measure(calc, clock, 5)
        assert calc.skew == TimeSpan(0)
        assert calc.exceeds(TimeSpan.SECOND) is False

    def test_returns_most_recent_measurement(self) -> None:
        calc, clock = _create_calculator()
        _measure(calc, clock, 3)
        assert calc.skew == TimeSpan.SECOND * 2
        # Remote midpoint is 7s, local midpoint is 5s, so skew is -2s
        _measure(calc, clock, 7)
        assert calc.skew == TimeSpan.SECOND * -2

    def test_no_measurements(self) -> None:
        calc = ClockSkewCalculator()
        assert calc.skew == TimeSpan(0)
        assert calc.round_trip == TimeSpan(0)
        assert calc.exceeds(TimeSpan.SECOND) is False

    def test_crude_timestamps(self) -> None:
        """Should measure the skew from a clock and a midpoint given as integers"""
        clock = [0]
        calc = ClockSkewCalculator(now=lambda: clock[0])
        calc.start()
        clock[0] = int(TimeSpan.SECOND * 10)
        calc.end(int(TimeSpan.SECOND * 3))
        assert calc.skew == TimeSpan.SECOND * 2
        assert calc.round_trip == TimeSpan.SECOND * 10
