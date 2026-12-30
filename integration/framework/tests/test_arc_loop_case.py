#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import NoReturn

import numpy as np
import pytest

import synnax as sy
from tests.driver.task import DriverTask
from tests.hitl.arc_loop_case import ArcLoopCase

_MS = int(sy.TimeSpan.MILLISECOND)


class _Loop(ArcLoopCase):
    """Holds only what check_round_trips uses, so it needs no Core."""

    input_channel = "in"

    def __init__(self) -> None:
        self.metrics = {}

    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        return []

    def fail(self, message: str | None = None) -> NoReturn:
        raise AssertionError(message)


def _flips(*trips_ms: int) -> np.ndarray:
    """Returns flips from 20 ms on, with the given times between them."""
    flips: np.ndarray = np.cumsum([20, *trips_ms]) * _MS
    return flips


class TestCheckRoundTrips:
    def test_should_say_when_the_worst_round_trip_began(self) -> None:
        flips = _flips(10, 90, *[10] * 30)
        with pytest.raises(AssertionError) as err:
            _Loop().check_round_trips(flips, start=0, end=int(flips[-1]))
        assert str(err.value) == (
            "A round trip took 90ms for round_trip, over 50ms. It began 30ms after the "
            "start of the check, as round trip 2 of 33"
        )

    def test_should_report_a_loop_that_stops(self) -> None:
        flips = _flips(*[10] * 30)
        with pytest.raises(AssertionError, match=r"It began 320ms .* trip 31 of 31"):
            _Loop().check_round_trips(flips, start=0, end=int(flips[-1]) + 60 * _MS)

    def test_should_record_when_the_worst_round_trip_began(self) -> None:
        loop = _Loop()
        flips = _flips(*[10] * 20, 40, *[10] * 20)
        loop.check_round_trips(flips, start=0, end=int(flips[-1]))
        assert loop.metrics["round_trip_max_ms"] == 40
        assert loop.metrics["round_trip_max_at_ms"] == 220
