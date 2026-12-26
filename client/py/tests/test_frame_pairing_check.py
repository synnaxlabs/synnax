#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

import synnax as sy


def _stamps(values: list[int]) -> sy.Series:
    return sy.Series(values, data_type=sy.DataType.TIMESTAMP)


@pytest.mark.framer
class TestFramePairingCheck:
    def test_channel_only_in_the_first_appended_frame(self) -> None:
        """Should stamp a channel by position when frames built by hand are appended
        and only the first holds the channel, as on main."""
        f = sy.Frame({1: _stamps([10, 20]), 2: sy.Series([1.5, 2.5])})
        f.append(sy.Frame({1: _stamps([30, 40])}))
        f.names = {1: "time", 2: "dog"}
        for s in f.series:
            s.clock = 1
        dog = f.to_df()["dog"]
        assert dog.index.astype("int64").tolist() == [10, 20, 30, 40]
        assert dog.isna().tolist() == [False, False, True, True]
        assert dog.dropna().tolist() == [1.5, 2.5]

    def test_channel_longer_than_the_last_appended_time(self) -> None:
        """Should stamp a channel from the first appended time series when the last one
        is too short to hold it."""
        f = sy.Frame({1: _stamps([10, 20, 30]), 2: sy.Series([1.5, 2.5, 3.5])})
        f.append(sy.Frame({1: _stamps([40])}))
        f.names = {1: "time", 2: "dog"}
        for s in f.series:
            s.clock = 1
        dog = f.to_df()["dog"].dropna()
        assert dog.index.astype("int64").tolist() == [10, 20, 30]
        assert dog.tolist() == [1.5, 2.5, 3.5]
