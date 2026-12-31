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
from tests.hitl.arc_timing import (
    MAX_LISTED_FIRES,
    Bound,
    describe_late_fires,
    measure_past_pause,
)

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


class TestLate:
    WARMUP = 100
    COUNT = 1600

    def _late(self, fire: int, seen: int = 0) -> bool:
        """Returns whether a run whose given fire is 785 µs late counts as late, from
        the fires that come after the first seen ones."""
        spacing = np.full(self.COUNT + 100, 10_000.0)
        spacing[fire] += 785
        return _BOUND.late(spacing[seen:], seen, self.WARMUP, self.COUNT)

    def test_should_find_a_late_fire(self) -> None:
        assert self._late(self.WARMUP)
        assert self._late(self.COUNT - 1)

    def test_should_find_a_late_fire_in_a_later_frame(self) -> None:
        assert self._late(1000, seen=50)
        assert self._late(1000, seen=1000)

    def test_should_ignore_a_late_fire_in_the_warmup(self) -> None:
        assert not self._late(self.WARMUP - 1)
        assert not self._late(self.WARMUP - 1, seen=50)

    def test_should_ignore_a_late_fire_after_the_last_judged_one(self) -> None:
        assert not self._late(self.COUNT)
        assert not self._late(self.COUNT, seen=1500)
        assert not self._late(self.COUNT + 50, seen=self.COUNT + 10)

    def test_should_ignore_a_stray_within_the_worst_bound(self) -> None:
        assert not _BOUND.late(np.full(200, 10_300.0), 0, self.WARMUP, self.COUNT)

    def test_should_find_an_early_fire(self) -> None:
        assert _BOUND.late(np.full(200, 9_600.0), 0, self.WARMUP, self.COUNT)


class TestDescribeLateFires:
    START = 1_798_530_606_000_000_000
    """2026-12-29 07:50:06 UTC, in nanoseconds."""

    def _describe(self, spacing: np.ndarray, warmup: int = 0) -> str | None:
        """Returns the description of a run that stored all of spacing."""
        times = self.START + np.cumsum(spacing * 1000).astype(np.int64)
        return describe_late_fires(_BOUND, spacing[warmup:], spacing, times)

    def test_should_describe_nothing_when_no_fire_is_late(self) -> None:
        assert self._describe(np.full(200, 10_300.0)) is None

    def test_should_give_the_time_and_stray_of_a_late_fire(self) -> None:
        spacing = np.full(200, 10_000.0)
        spacing[99:101] = 10_517.2, 9_482.9
        assert self._describe(spacing) == (
            "2 spacings strayed over 300 µs. The fires that end them (UTC, stray): "
            "07:50:07.000517 (+517.2 µs), 07:50:07.010000 (-517.1 µs)."
        )

    def test_should_ignore_a_late_fire_in_the_warmup(self) -> None:
        spacing = np.full(200, 10_000.0)
        spacing[50] = 12_000
        assert self._describe(spacing, warmup=100) is None

    def test_should_cap_the_list(self) -> None:
        report = self._describe(np.full(200, 11_000.0))
        assert report is not None
        assert report.startswith("200 spacings strayed")
        assert report.count("+1000.0 µs") == MAX_LISTED_FIRES
        assert report.endswith(f", and {200 - MAX_LISTED_FIRES} more.")

    def test_should_say_when_the_core_stored_no_late_fire(self) -> None:
        empty = np.array([], dtype=np.int64)
        report = describe_late_fires(_BOUND, np.full(1, 11_000.0), empty, empty)
        assert report is not None
        assert "not in the stored data" in report


class TestMeasurePastPause:
    def _run(
        self, failures: list[str | None], pauses: list[int | None]
    ) -> tuple[str | None, int]:
        """Returns the result, and how many of the failures were measured."""
        left, counts = iter(failures), iter(pauses)
        result = measure_past_pause(lambda: next(left), lambda: next(counts))
        return result, len(failures) - len(list(left))

    def test_should_measure_a_pass_once(self) -> None:
        assert self._run([None, "late"], [7, 8]) == (None, 1)

    def test_should_keep_a_failure_with_no_pause(self) -> None:
        assert self._run(["late", None], [7, 7]) == ("late", 1)

    def test_should_measure_again_after_a_pause(self) -> None:
        assert self._run(["late", None], [7, 8]) == (None, 2)

    def test_should_keep_a_failure_when_a_count_is_unknown(self) -> None:
        assert self._run(["late", None], [None, 8]) == ("late", 1)
        assert self._run(["late", None], [7, None]) == ("late", 1)

    def test_should_keep_a_failure_that_repeats_after_a_pause(self) -> None:
        assert self._run(["late", "late again", None], [7, 8]) == ("late again", 2)
