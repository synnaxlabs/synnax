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

from tests.hitl.can import find_gaps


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
