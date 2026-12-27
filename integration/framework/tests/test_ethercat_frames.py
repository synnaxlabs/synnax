#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from datetime import UTC, datetime

import numpy as np

import synnax as sy
from tests.hitl.ethercat_frames import Gaps

_PERIOD = int((500 * sy.Rate.HZ).period)
_START = int(sy.Timestamp(datetime(2026, 12, 18, 10, 0, 0, tzinfo=UTC)))


def _times(count: int, *missing: int) -> np.ndarray:
    """Returns the times of count samples at 500 Hz from _START, without the samples at
    the indices in missing."""
    times = _START + np.arange(count, dtype=np.int64) * _PERIOD
    return np.delete(times, list(missing))


class TestGaps:
    def test_should_report_no_gaps_for_a_steady_run(self) -> None:
        gaps = Gaps(_times(1000), _PERIOD)
        assert gaps.over_two == 0
        assert int(gaps.diffs.max()) == _PERIOD
        assert str(gaps) == (
            "The longest gap was 2ms, from 10:00:00.000 UTC, 0ns after the first "
            "sample. 0 gaps missed samples, and 0 of them were over 2 periods. The "
            "gaps (UTC, missed samples): none."
        )

    def test_should_count_a_gap_of_2_periods_as_1_missed_sample(self) -> None:
        gaps = Gaps(_times(1000, 500), _PERIOD)
        assert gaps.over_two == 0
        assert str(gaps) == (
            "The longest gap was 4ms, from 10:00:00.998 UTC, 998ms after the first "
            "sample. 1 gaps missed samples, and 0 of them were over 2 periods. The "
            "gaps (UTC, missed samples): 10:00:00.998 (1)."
        )

    def test_should_count_a_gap_of_3_periods_as_over_2_periods(self) -> None:
        gaps = Gaps(_times(1000, 500, 501), _PERIOD)
        assert gaps.over_two == 1
        assert int(gaps.diffs.max()) == 3 * _PERIOD
        assert str(gaps).endswith(
            "1 gaps missed samples, and 1 of them were over 2 periods. The gaps "
            "(UTC, missed samples): 10:00:00.998 (2)."
        )

    def test_should_cut_the_list_after_40_gaps(self) -> None:
        gaps = Gaps(_times(1000, *range(10, 910, 20)), _PERIOD)
        listed = str(gaps).split("missed samples): ")[1]
        assert "45 gaps missed samples" in str(gaps)
        assert listed.count("(1)") == 40
        assert listed.endswith("10:00:01.578 (1), ....")
