#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from typing import Literal

import numpy as np
import pandas as pd
import pytest

import synnax as sy
from alamos import NOOP
from synnax.framer import Deleter
from tests.channel import create_indexed, create_stored
from x.telem import seconds_linspace


@pytest.mark.framer
@pytest.mark.delete
class TestDeleter:
    @pytest.mark.parametrize("by", ["key", "name"])
    def test_basic_delete(
        self,
        stored_channel: sy.Channel,
        client: sy.Synnax,
        by: Literal["key", "name"],
    ) -> None:
        """Should delete the samples in a time range from a channel named by its key or
        its name."""
        ch = stored_channel
        with client.open_writer(sy.TimeSpan.SECOND * 1, ch) as w:
            stamps = seconds_linspace(1, count=50)
            w.write(pd.DataFrame({"time": stamps, ch.key: np.arange(50.0)}))
            w.commit()

        client.delete(
            [ch.key if by == "key" else ch.name],
            sy.TimeRange(0, sy.Timestamp(25 * sy.TimeSpan.SECOND)),
        )

        series = ch.read(sy.TimeRange.MAX)
        assert series.to_numpy().tolist() == list(range(24, 50))
        assert series.time_range == sy.TimeRange(
            sy.Timestamp(25 * sy.TimeSpan.SECOND),
            sy.Timestamp(50 * sy.TimeSpan.SECOND) + sy.TimeSpan.NANOSECOND,
        )

    def test_delete_channel_not_found_key(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        ch, deleted = stored_channel, create_stored(client, sy.DataType.FLOAT64)
        ch.write(0, np.arange(50.0), time=seconds_linspace(1, count=50))
        # Delete the other channel first so we know its key is not found
        client.channels.delete([deleted])
        with pytest.raises(sy.NotFoundError):
            client.delete([ch.key, deleted.key], sy.TimeRange.MAX)

        data = ch.read(sy.TimeRange.MAX)
        assert data.size == 50 * 8

    def test_delete_with_writer(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        ch = stored_channel
        with client.open_writer(sy.Timestamp(1 * sy.TimeSpan.SECOND), ch.key):
            with pytest.raises(sy.UnauthorizedError):
                client.delete(
                    [ch.key],
                    sy.TimeRange(
                        sy.Timestamp(1 * sy.TimeSpan.SECOND).range(
                            sy.Timestamp(2 * sy.TimeSpan.SECOND)
                        )
                    ),
                )

    def test_delete_index_alone(self, client: sy.Synnax) -> None:
        """Should refuse to delete the stamps of an index that an older client made
        while a channel on it keeps its samples."""
        ch1, ch2 = create_indexed(client, sy.DataType.FLOAT32)
        timestamps = [
            sy.Timestamp(0),
            sy.Timestamp(1 * sy.TimeSpan.SECOND),
            sy.Timestamp(2 * sy.TimeSpan.SECOND),
            sy.Timestamp(3 * sy.TimeSpan.SECOND),
            sy.Timestamp(4 * sy.TimeSpan.SECOND),
        ]
        client.write(
            0,
            {
                ch1.key: np.array(timestamps),
                ch2.key: np.array([0, 1, 2, 3, 4], dtype=np.float32),
            },
        )

        with pytest.raises(
            sy.Error,
            match=rf'channel "{re.escape(ch1.name)}": cannot delete the index'
            rf'.*channel "{re.escape(ch2.name)}": depends on the index',
        ):
            client.delete(
                [ch1.key],
                sy.TimeRange(
                    sy.Timestamp(1 * sy.TimeSpan.SECOND).range(
                        sy.Timestamp(2 * sy.TimeSpan.SECOND)
                    )
                ),
            )


@pytest.mark.framer
@pytest.mark.delete
class TestDeleterCrudeTimeRange:
    @pytest.mark.parametrize("form", ["tuple", "mapping"])
    def test_crude_time_range(
        self,
        stored_channel: sy.Channel,
        client: sy.Synnax,
        form: Literal["tuple", "mapping"],
    ) -> None:
        """Should delete the samples in a time range given as a tuple or a mapping"""
        ch = stored_channel
        ch.write(0, np.arange(50.0), time=seconds_linspace(1, count=50))
        start, end = sy.Timestamp(0), sy.Timestamp(25 * sy.TimeSpan.SECOND)
        tr: sy.telem.CrudeTimeRange = (
            (start, end) if form == "tuple" else {"start": start, "end": end}
        )
        Deleter(client=client._transport.unary, instrumentation=NOOP).delete(
            [ch.key], tr
        )
        series = ch.read(sy.TimeRange.MAX)
        assert series.to_numpy().size == 26
        assert series.time_range is not None
        assert series.time_range.start == sy.Timestamp(25 * sy.TimeSpan.SECOND)
