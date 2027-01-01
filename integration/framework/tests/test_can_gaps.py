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

from tests.hitl.can import describe_gap, find_gaps


@pytest.mark.parametrize(
    ("lost", "gaps"),
    [
        ([], []),
        ([7], [(7, 1)]),
        ([3, 4, 5], [(3, 3)]),
        ([0, 1, 5, 9, 10], [(0, 2), (5, 1), (9, 2)]),
    ],
)
def test_finds_each_gap(lost: list[int], gaps: list[tuple[int, int]]) -> None:
    """Should give the first value and the length of each run of lost values."""
    assert find_gaps(np.array(lost, dtype=np.uint32)) == gaps


_START = 1_798_530_022_000_000_000
"""2026-12-29 07:40:22 UTC, in nanoseconds."""


def _receive(steps: list[int]) -> np.ndarray:
    """Returns the times of frames with steps microseconds between them."""
    return _START + np.cumsum([0, *steps], dtype=np.int64) * 1_000


def test_describes_the_frames_around_a_gap() -> None:
    """Should give the times and the steps around the gap, and the commands."""
    got = np.array([0, 1, 2, 3, 4, 8, 9, 10, 11, 12], dtype=np.uint32)
    times = _receive([115, 115, 115, 115, 460, 50, 52, 115, 115])
    assert describe_gap(5, 3, got, times, np.arange(13)) == (
        "Lost 3 from 5: read 4 at 07:40:22.000460 and 8 at 07:40:22.000920, 460 µs "
        "apart. The usual step is 115 µs, so 4 steps take 460 µs. The steps before "
        "are 115, 115, 115, 115 µs. The next steps are 50, 52, 115, 115 µs. The Core "
        "has 3 of the 3 commands."
    )


def test_describes_a_jump_before_the_gap() -> None:
    """Should show a jump that is three frames before the gap, where the step over the
    gap itself is short."""
    got = np.array([*range(10), *range(32, 38)], dtype=np.uint32)
    times = _receive([*[115] * 6, 2_600, 20, 22, 84, *[115] * 5])
    text = describe_gap(10, 22, got, times, np.arange(38))
    assert "84 µs apart. The usual step is 115 µs, so 23 steps take 2645 µs." in text
    assert "The steps before are 115, 115, 2600, 20, 22 µs." in text


def test_describes_a_gap_after_the_first_frame() -> None:
    """Should say that no step comes before the first frame."""
    got = np.array([0, 2, 3], dtype=np.uint32)
    text = describe_gap(1, 1, got, _receive([230, 115]), np.arange(4))
    assert "The steps before are none." in text


def test_describes_a_gap_that_took_no_time() -> None:
    """Should show one usual step over the gap and no jump before it."""
    got = np.array([0, 1, 4, 5], dtype=np.uint32)
    text = describe_gap(2, 2, got, _receive([115, 115, 115]), np.array([0, 1, 2, 4, 5]))
    assert "115 µs apart" in text
    assert "The steps before are 115 µs." in text
    assert "The Core has 1 of the 2 commands." in text


def test_describes_a_gap_before_the_last_frame() -> None:
    """Should say that no step follows the last frame."""
    got = np.array([0, 1, 3], dtype=np.uint32)
    text = describe_gap(2, 1, got, _receive([115, 230]), np.arange(4))
    assert "The next steps are none." in text


@pytest.mark.parametrize(("first", "side"), [(0, "before"), (4, "after")])
def test_describes_a_gap_at_an_end(first: int, side: str) -> None:
    """Should describe a gap that has a frame on one side only."""
    got = np.array([2, 3], dtype=np.uint32)
    assert describe_gap(first, 2, got, _receive([115]), np.arange(6)) == (
        f"Lost 2 from {first}, with no frame just {side}. The Core has 2 of the 2 "
        "commands."
    )
