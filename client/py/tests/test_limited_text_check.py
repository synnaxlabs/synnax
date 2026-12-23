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
from freighter.mock import MockUnaryClient
from synnax.channel.payload import Payload
from synnax.channel.retrieve import Retriever
from synnax.channel.types_gen import RetrieveResponse
from synnax.framer.adapter import ReadFrameAdapter

_INDEX = Payload(key=1, name="t", data_type=sy.DataType.TIMESTAMP, is_index=True)
_NUMBER = Payload(key=2, name="n", data_type=sy.DataType.FLOAT64, index=1)
_TEXT = Payload(key=3, name="s", data_type=sy.DataType.STRING, index=1)


@pytest.mark.framer
class TestLimitedTextCheck:
    @pytest.mark.parametrize(
        "channels", [[_INDEX, _TEXT], [_INDEX, _NUMBER, _TEXT]], ids=["text", "both"]
    )
    def test_to_df_of_a_read_that_names_an_index(self, channels: list[Payload]) -> None:
        """Should convert a limited read of an older index channel and a text channel.
        The Core reduces the index and keeps each text, and it sends no other stamps of
        a clock that the read names."""
        series = {
            1: sy.Series(
                [10, 30],
                data_type=sy.DataType.TIMESTAMP,
                alignment_multiple=2,
                clock=1,
            ),
            2: sy.Series([1.0, 3.0], alignment_multiple=2, clock=1),
            3: sy.Series(["a", "b", "c", "d"], clock=1),
        }
        adapter = ReadFrameAdapter(
            Retriever(
                client=MockUnaryClient(responses=[RetrieveResponse(channels=channels)])
            ),
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=2),
        )
        keys = [ch.key for ch in channels]
        adapter.update(keys)
        frame = adapter.adapt(sy.Frame(keys, [series[k] for k in keys]))
        assert frame.to_df()["s"].dropna().tolist() == ["a", "b", "c", "d"]
