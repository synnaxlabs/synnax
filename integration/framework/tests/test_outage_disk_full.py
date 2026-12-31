#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import numpy as np
import pytest

import synnax as sy
from tests.driver.outage_counter import PERIOD, WARM_UP_SAMPLES
from tests.driver.outage_disk_full import check_counts, last_count

LAST = WARM_UP_SAMPLES + 420
CUT = sy.Timestamp(1_000 * sy.TimeSpan.SECOND)
COUNTS = np.arange(1, LAST + 1)
# The task pauses over the cut, so the counts after the warm up start past it.
TIMES = int(CUT) + (COUNTS - WARM_UP_SAMPLES) * int(PERIOD)
STOPPING = sy.Timestamp(int(TIMES[-1]))


def check(times: np.ndarray, counts: np.ndarray) -> None:
    check_counts(times, counts, last=LAST, cut=CUT, stopping=STOPPING)


def series(*counts: int) -> bytes:
    """Returns counts as the samples of a series in the spool."""
    data = b"".join(count.to_bytes(8, "little") for count in counts)
    return b"\n" + bytes([len(data)]) + data


class TestLastCount:
    def test_empty(self) -> None:
        """Should return the last count of the warm up for an empty spool."""
        assert last_count(b"") == WARM_UP_SAMPLES

    @pytest.mark.parametrize("last", [101, 266, 519, 520, 600])
    def test_last(self, last: int) -> None:
        """Should return the last count, also when a size and a low count look like
        the next one, as 8 and 2 look like 520."""
        assert last_count(b"".join(map(series, range(1, last + 1)))) == last

    def test_batch(self) -> None:
        """Should find counts that share a series."""
        assert last_count(series(101, 102, 103) + series(104)) == 104


class TestCheckCounts:
    def test_whole(self) -> None:
        """Should accept each count once and in order."""
        check(TIMES, COUNTS)

    @pytest.mark.parametrize(
        "lost", [0, WARM_UP_SAMPLES, WARM_UP_SAMPLES + 200, LAST - 1]
    )
    def test_lost(self, lost: int) -> None:
        """Should fail on one lost count, also the first or last one of the spool."""
        with pytest.raises(AssertionError, match=r"in place of|the spool had"):
            check(np.delete(TIMES, lost), np.delete(COUNTS, lost))

    @pytest.mark.parametrize("repeated", [0, WARM_UP_SAMPLES, LAST - 1])
    def test_repeated(self, repeated: int) -> None:
        """Should fail on one count that the Core has twice."""
        with pytest.raises(AssertionError, match=r"in place of|the spool had"):
            check(
                np.insert(TIMES, repeated, TIMES[repeated]),
                np.insert(COUNTS, repeated, COUNTS[repeated]),
            )

    def test_order(self) -> None:
        """Should fail on times that go back."""
        times = TIMES.copy()
        times[[200, 201]] = times[[201, 200]]
        with pytest.raises(AssertionError, match="repeat or go back"):
            check(times, COUNTS)
