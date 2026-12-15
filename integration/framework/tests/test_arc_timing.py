#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import numpy as np

import synnax as sy
from tests.hitl.arc_timing import Bound

_BOUND = Bound("high", 100 * sy.Rate.HZ, max_us=300, p99_us=10)
_FIRES = 1500


def _strays(*late_us: float) -> np.ndarray:
    """Returns the strays of a run whose fires are 1 µs late, but for late_us. A late
    fire makes one spacing long and the next one short by the same time."""
    strays = np.ones(_FIRES)
    strays[: 2 * len(late_us)] = np.repeat(late_us, 2)
    return strays


class TestCheck:
    def test_should_pass_a_steady_run(self) -> None:
        assert _BOUND.check(_strays()) is None

    def test_should_pass_a_few_stalls(self) -> None:
        assert _BOUND.check(_strays(71, 104, 134)) is None

    def test_should_fail_one_stall_over_the_worst_bound(self) -> None:
        assert _BOUND.check(_strays(785)) == (
            "high at 100 Hz strayed worst 785.0 µs, over the 300 µs bound"
        )

    def test_should_fail_when_more_than_one_percent_of_fires_stray(self) -> None:
        assert _BOUND.check(_strays(*[50] * 10)) == (
            "high at 100 Hz strayed p99 50.0 µs, over the 10 µs bound"
        )

    def test_should_show_a_stray_just_over_its_bound(self) -> None:
        assert _BOUND.check(np.full(_FIRES, 10.3)) == (
            "high at 100 Hz strayed p99 10.3 µs, over the 10 µs bound"
        )

    def test_should_name_both_bounds_when_both_are_over(self) -> None:
        assert _BOUND.check(_strays(*[400] * 10)) == (
            "high at 100 Hz strayed p99 400.0 µs, over the 10 µs bound and "
            "worst 400.0 µs, over the 300 µs bound"
        )

    def test_should_not_check_p99_without_a_bound_on_it(self) -> None:
        bound = Bound("auto", 1000 * sy.Rate.HZ, max_us=5000)
        assert bound.check(np.full(_FIRES, 4000.0)) is None
