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
from x.telem import seconds_linspace


def _held(first: int, last: int) -> sy.TimeRange:
    """The time range of samples from the second first to the second last."""
    return sy.TimeRange(
        sy.Timestamp(first * sy.TimeSpan.SECOND),
        sy.Timestamp(last * sy.TimeSpan.SECOND) + sy.TimeSpan.NANOSECOND,
    )


@pytest.mark.framer
class TestReadTimeRanges:
    def test_each_write(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should give a time range for each write, cut to the time range asked for"""
        ch = stored_channel
        for start in (5, 50):
            client.write(
                sy.Timestamp(start * sy.TimeSpan.SECOND),
                {"time": seconds_linspace(start, count=3), ch.key: np.arange(3.0)},
            )
        assert client.read_time_ranges(sy.TimeRange.MAX, ch.key) == [
            _held(5, 7),
            _held(50, 52),
        ]
        cut = sy.TimeRange(6 * sy.TimeSpan.SECOND, 40 * sy.TimeSpan.SECOND)
        assert client.read_time_ranges(cut, ch.name) == [_held(6, 7)]

    def test_no_samples(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should give no time ranges for a channel with no stored samples"""
        assert client.read_time_ranges(sy.TimeRange.MAX, stored_channel.key) == []

    def test_calculated(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should refuse a calculated channel"""
        calculated = client.calculations.create(
            name=f"{stored_channel.name}_doubled",
            expression=f"return {stored_channel.name} * 2",
        )
        with pytest.raises(sy.ValidationError, match="stores no samples"):
            client.read_time_ranges(sy.TimeRange.MAX, calculated.output)

    def test_no_channel(self, client: sy.Synnax) -> None:
        """Should refuse a name that no channel has"""
        with pytest.raises(sy.NotFoundError):
            client.read_time_ranges(sy.TimeRange.MAX, "no_such_channel")
