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
from tests.test_frame import _read, _values


def _refuse(clock: int) -> None:
    raise sy.AccessDenied("no access")


@pytest.mark.framer
class TestRefusedTimeCheck:
    """Channel 3 (d) has a time that the caller may not read, and channel 4 has no
    index."""

    @pytest.mark.parametrize("keys", [[3, 4], [4, 3]])
    def test_order_of_columns(self, keys: list[int]) -> None:
        """Should refuse to_df in any order of the columns."""
        series = {3: _values([1.0], 0, 1), 4: _values([5.0], 0, 0)}
        fr = _read(keys, sy.Frame(keys, [series[k] for k in keys]), read_clock=_refuse)
        with pytest.raises(sy.AccessDenied, match="No access to the time of d"):
            fr.to_df()

    def test_select_by_value(self) -> None:
        """Should select samples by value, which needs no time."""
        fr = _read(
            [3], sy.Frame([3], [_values([1.0, 2.0, 3.0], 0, 1)]), read_clock=_refuse
        )
        assert list(fr[np.asarray(fr["d"]) > 1.5]["d"]) == [2.0, 3.0]
