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
from pydantic import BaseModel

import synnax as sy
from alamos import NOOP
from freighter import Middleware
from synnax.framer import Deleter
from x.strings import random_name
from x.telem import seconds_linspace


@pytest.mark.framer
@pytest.mark.delete
class TestDeleter:
    @pytest.mark.parametrize("by", ["key", "name"])
    def test_basic_delete(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        by: Literal["key", "name"],
    ) -> None:
        """Should delete the samples in a time range from a channel named by its key or
        its name."""
        idx_ch, _ = indexed_pair
        with client.open_writer(sy.TimeSpan.SECOND * 1, idx_ch) as w:
            data = seconds_linspace(1, count=50)
            w.write(pd.DataFrame({idx_ch.key: data}))
            w.commit()

        client.delete(
            [idx_ch.key if by == "key" else idx_ch.name],
            sy.TimeRange(0, sy.Timestamp(25 * sy.TimeSpan.SECOND)),
        )

        series = idx_ch.read(sy.TimeRange.MAX)
        assert series.to_numpy().size == 26
        assert series.time_range == sy.TimeRange(
            sy.Timestamp(25 * sy.TimeSpan.SECOND),
            sy.Timestamp(50 * sy.TimeSpan.SECOND) + sy.TimeSpan.NANOSECOND,
        )

    def test_delete_channel_not_found_key(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        idx_ch, data_ch = indexed_pair
        client.write(0, idx_ch.key, seconds_linspace(1, count=50))
        # Delete the data channel first so we know the keys are not found
        client.channels.delete([data_ch])
        with pytest.raises(sy.NotFoundError):
            client.delete([idx_ch.key, data_ch.key], sy.TimeRange.MAX)

        data = idx_ch.read(sy.TimeRange.MAX)
        assert data.size == 50 * 8

    def test_delete_with_writer(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        idx_ch, _ = indexed_pair
        with client.open_writer(sy.Timestamp(1 * sy.TimeSpan.SECOND), idx_ch.key):
            with pytest.raises(sy.UnauthorizedError):
                client.delete(
                    [idx_ch.key],
                    sy.TimeRange(
                        sy.Timestamp(1 * sy.TimeSpan.SECOND).range(
                            sy.Timestamp(2 * sy.TimeSpan.SECOND)
                        )
                    ),
                )

    def test_delete_index_alone(self, client: sy.Synnax) -> None:
        ch1 = client.channels.create(
            sy.Channel(
                name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
            )
        )

        ch2 = sy.Channel(
            name=random_name(),
            data_type=sy.DataType.FLOAT32,
            index=ch1.key,
        )

        ch2 = client.channels.create(ch2)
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


class _RecordingUnaryClient:
    """Records the last request it receives and answers with an empty response."""

    def __init__(self) -> None:
        self.req: BaseModel | None = None

    def use(self, *middleware: Middleware) -> None:
        pass

    def send[Q: BaseModel, R: BaseModel](
        self,
        target: str,
        req: Q,
        res_t: type[R],
        *,
        params: dict[str, str] | None = None,
    ) -> R:
        self.req = req
        return res_t()


@pytest.mark.framer
@pytest.mark.delete
class TestDeleterCrudeTimeRange:
    @pytest.mark.parametrize("crude", [(1, 5), {"start": 1, "end": 5}])
    def test_crude_time_range(self, crude: sy.telem.CrudeTimeRange) -> None:
        """Should send the bounds of a time range given as a tuple or a mapping"""
        unary = _RecordingUnaryClient()
        Deleter(client=unary, instrumentation=NOOP).delete([1], crude)
        assert unary.req is not None
        assert unary.req.model_dump()["bounds"] == sy.TimeRange(1, 5).model_dump()
