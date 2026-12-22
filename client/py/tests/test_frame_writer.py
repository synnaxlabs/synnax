#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import json
import threading
from collections.abc import AsyncGenerator, Awaitable, Callable
from contextlib import asynccontextmanager, suppress
from types import MappingProxyType
from typing import Any, override

import numpy as np
import pandas as pd
import pytest
from pydantic import BaseModel
from websockets.asyncio.server import ServerConnection, serve
from websockets.exceptions import ConnectionClosed

import synnax as sy
from freighter import (
    EOF,
    URL,
    AsyncWebsocketClient,
    Middleware,
    Stream,
    UnaryClient,
    WebsocketClient,
)
from freighter.mock import MockUnaryClient
from synnax.channel.payload import Payload
from synnax.channel.retrieve import Retriever
from synnax.exceptions import create_registry
from synnax.framer.adapter import WriteFrameAdapter
from synnax.framer.codec import (
    HIGH_PERF_SPECIAL_CHAR,
    LOW_PERF_SPECIAL_CHAR,
    Codec as FrameCodec,
)
from synnax.framer.frame import FramePayload
from synnax.framer.writer import (
    AsyncWriter,
    Writer,
    WriterCommand,
)
from tests.channel import RetrieveCounter, create_indexed
from tests.framer import ChannelUnaryClient, SlowUnaryClient, framer_client
from x.codec import Codec, JSONCodec
from x.exceptions import ExceptionPayload, Registry
from x.strings import random_name
from x.telem import CrudeSeries, seconds_linspace


def _write_variable(
    client: sy.Synnax, data_type: sy.DataType, samples: list[Any]
) -> sy.MultiSeries:
    """Writes samples to a new indexed channel of data_type and reads them back."""
    idx, data = create_indexed(client, data_type)
    with client.open_writer(
        start=1 * sy.TimeSpan.SECOND, channels=[idx.key, data.key]
    ) as w:
        w.write({idx.key: seconds_linspace(1, count=len(samples)), data.key: samples})
        w.commit()
    return client.read(sy.TimeRange.MAX, data.key)


def _assert_authority_change(
    client: sy.Synnax,
    indexed_pair: tuple[sy.Channel, sy.Channel],
    change: Callable[[sy.Writer, sy.Channel, sy.Channel], None],
) -> None:
    """Asserts a lower-authority writer is blocked until `change` raises w1."""
    start = sy.TimeSpan.SECOND * 1
    idx_ch, data_ch = indexed_pair
    w1 = client.open_writer(start=start, channels=indexed_pair, authorities=100)
    w2 = client.open_writer(start=start, channels=indexed_pair, authorities=200)

    def write() -> None:
        w1.write(
            pd.DataFrame(
                {
                    idx_ch.key: seconds_linspace(1, count=10),
                    data_ch.key: np.random.rand(10).astype(np.float64),
                }
            )
        )
        w1.commit()

    try:
        write()
        assert len(data_ch.read(sy.TimeRange.MAX)) == 0
        change(w1, idx_ch, data_ch)
        write()
        assert len(data_ch.read(sy.TimeRange.MAX)) == 10
    finally:
        w1.close()
        w2.close()


@pytest.mark.framer
@pytest.mark.writer
class TestWriteTime:
    """The time of a write, against a live Core. No index channel is named time."""

    def test_writer_with_index(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should store the time of a write in the index channel of the writer."""
        idx, data = indexed_pair
        stamps = seconds_linspace(1, count=3)
        with client.open_writer(1 * sy.TimeSpan.SECOND, [idx.key, data.key]) as w:
            w.write({"time": stamps, data.key: [1.0, 2.0, 3.0]})
            w.commit()
        assert list(idx.read(sy.TimeRange.MAX)) == stamps
        assert list(data.read(sy.TimeRange.MAX)) == [1.0, 2.0, 3.0]

    def test_writer_without_index(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should store the time of a write in the index channel of a data channel when
        the writer opens on the data channel alone."""
        idx, data = indexed_pair
        stamps = seconds_linspace(1, count=3)
        with client.open_writer(1 * sy.TimeSpan.SECOND, data.key) as w:
            w.write({"time": stamps, data.key: [1.0, 2.0, 3.0]})
            w.commit()
        assert list(idx.read(sy.TimeRange.MAX)) == stamps
        assert list(data.read(sy.TimeRange.MAX)) == [1.0, 2.0, 3.0]

    def test_two_indexes(self, client: sy.Synnax) -> None:
        """Should store one time in the index channel of each channel of a write."""
        idx_a, a = create_indexed(client, sy.DataType.FLOAT64)
        idx_b, b = create_indexed(client, sy.DataType.FLOAT64)
        stamps = seconds_linspace(1, count=2)
        with client.open_writer(1 * sy.TimeSpan.SECOND, [a.key, b.key]) as w:
            w.write({"time": stamps, a.key: [1.0, 2.0], b.key: [3.0, 4.0]})
            w.commit()
        assert list(idx_a.read(sy.TimeRange.MAX)) == stamps
        assert list(idx_b.read(sy.TimeRange.MAX)) == stamps

    def test_one_call(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should store the time of a one-call write that names no index channel."""
        idx, data = indexed_pair
        stamps = seconds_linspace(1, count=3)
        client.write(stamps[0], {"time": stamps, data.key: [1.0, 2.0, 3.0]})
        assert list(idx.read(sy.TimeRange.MAX)) == stamps

    def test_one_call_dataframe(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should store the time column of a DataFrame in a one-call write."""
        idx, data = indexed_pair
        stamps = seconds_linspace(1, count=2)
        client.write(stamps[0], pd.DataFrame({"time": stamps, data.name: [1.0, 2.0]}))
        assert list(idx.read(sy.TimeRange.MAX)) == stamps

    def test_channel_with_no_index(self, client: sy.Synnax) -> None:
        """Should store and read back the time of a data channel that has no index
        channel."""
        data = client.channels.create(name=random_name(), data_type=sy.DataType.FLOAT64)
        assert not data.virtual
        assert data.index == 0
        stamps = seconds_linspace(1, count=3)
        with client.open_writer(stamps[0], data.key) as w:
            w.write({"time": stamps, data.key: [1.0, 2.0, 3.0]})
            w.commit()
        frame = client.read(sy.TimeRange.MAX, [data.key])
        assert list(frame[data.key]) == [1.0, 2.0, 3.0]
        assert list(frame.time(data.key)) == stamps


def _times(client: sy.Synnax, ch: sy.Channel) -> list[int]:
    """Returns the time of each stored sample of ch."""
    time = client.read(sy.TimeRange.MAX, [ch.key]).time(ch.key)
    stamps: list[int] = time.to_numpy().astype(np.int64).tolist()
    return stamps


@pytest.mark.framer
@pytest.mark.writer
class TestTimeGroups:
    """The time options of a writer, against a live Core."""

    @pytest.mark.parametrize("named_by", ["key", "name", "both"])
    def test_two_groups(self, client: sy.Synnax, named_by: str) -> None:
        """Should store each channel with its own times when one writer writes two
        groups in turn."""
        _, a = create_indexed(client, sy.DataType.FLOAT64)
        _, b = create_indexed(client, sy.DataType.FLOAT64)
        ref_a: int | str = a.name if named_by != "key" else a.key
        ref_b: int | str = b.name if named_by == "name" else b.key
        start = 1 * sy.TimeSpan.SECOND
        with client.open_writer(
            start, [a.key, b.key], time_groups=[[ref_a], [ref_b]]
        ) as w:
            w.write({"time": seconds_linspace(1, count=2), a.key: [1.0, 2.0]})
            w.write({"time": seconds_linspace(5, count=1), b.key: [3.0]})
            w.write({"time": seconds_linspace(3, count=1), a.key: [4.0]})
            w.commit()
        assert _times(client, a) == [int(t) for t in seconds_linspace(1, count=3)]
        assert _times(client, b) == [int(t) for t in seconds_linspace(5, count=1)]
        assert list(a.read(sy.TimeRange.MAX)) == [1.0, 2.0, 4.0]
        assert list(b.read(sy.TimeRange.MAX)) == [3.0]

    def test_groups_on_one_index(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should send one time for two groups that share an index channel."""
        idx, a = indexed_pair
        b = client.channels.create(
            name=random_name(), index=idx.key, data_type=sy.DataType.FLOAT64
        )
        stamps = seconds_linspace(1, count=2)
        with client.open_writer(
            stamps[0], [a.key, b.key], time_groups=[[a.key], [b.key]]
        ) as w:
            w.write({"time": stamps, a.key: [1.0, 2.0], b.key: [3.0, 4.0]})
            w.commit()
        assert list(idx.read(sy.TimeRange.MAX)) == stamps
        assert list(b.read(sy.TimeRange.MAX)) == [3.0, 4.0]

    def test_group_on_two_indexes(self, client: sy.Synnax) -> None:
        """Should store the time of a group in each index channel of the group."""
        idx_a, a = create_indexed(client, sy.DataType.FLOAT64)
        idx_b, b = create_indexed(client, sy.DataType.FLOAT64)
        stamps = seconds_linspace(1, count=2)
        with client.open_writer(
            stamps[0], [a.key, b.key], time_groups=[[a.key, b.key]]
        ) as w:
            w.write({"time": stamps, a.key: [1.0, 2.0], b.key: [3.0, 4.0]})
            w.commit()
        assert list(idx_a.read(sy.TimeRange.MAX)) == stamps
        assert list(idx_b.read(sy.TimeRange.MAX)) == stamps

    def test_channel_in_no_group(self, client: sy.Synnax) -> None:
        """Should store a channel in no group at the times of its index channel, also
        when that index channel times a group."""
        _, a = create_indexed(client, sy.DataType.FLOAT64)
        idx_b, b = create_indexed(client, sy.DataType.FLOAT64)
        idx_c, c = create_indexed(client, sy.DataType.FLOAT64)
        d = client.channels.create(
            name=random_name(), index=idx_b.key, data_type=sy.DataType.FLOAT64
        )
        stamps = seconds_linspace(1, count=2)
        with client.open_writer(
            stamps[0], [a.key, b.key, c.key, d.key], time_groups=[[a.key, b.key]]
        ) as w:
            w.write(
                {
                    "time": stamps[:1],
                    a.key: [1.0],
                    b.key: [2.0],
                    c.key: [3.0],
                    d.key: [4.0],
                }
            )
            w.write({"time": stamps[1:], c.key: [5.0]})
            w.commit()
        assert list(idx_b.read(sy.TimeRange.MAX)) == stamps[:1]
        assert list(d.read(sy.TimeRange.MAX)) == [4.0]
        assert list(idx_c.read(sy.TimeRange.MAX)) == stamps
        assert list(c.read(sy.TimeRange.MAX)) == [3.0, 5.0]

    @pytest.mark.asyncio
    async def test_two_groups_async(self, client: sy.Synnax) -> None:
        """Should write two groups through an async writer."""
        _, a = create_indexed(client, sy.DataType.FLOAT64)
        _, b = create_indexed(client, sy.DataType.FLOAT64)
        async with await client.open_async_writer(
            1 * sy.TimeSpan.SECOND, [a.key, b.key], time_groups=[[a.key], [b.key]]
        ) as w:
            await w.write({"time": seconds_linspace(1, count=1), a.key: [1.0]})
            await w.write({"time": seconds_linspace(2, count=1), b.key: [2.0]})
            await w.commit()
        assert _times(client, a) == [int(t) for t in seconds_linspace(1, count=1)]
        assert _times(client, b) == [int(t) for t in seconds_linspace(2, count=1)]

    def test_time_of(self, client: sy.Synnax) -> None:
        """Should store the samples at the stamps of the source channel."""
        idx, source = create_indexed(client, sy.DataType.FLOAT64)
        stamps = seconds_linspace(1, count=3)
        client.write(stamps[0], {"time": stamps, source.key: [1.0, 2.0, 3.0]})
        derived = client.channels.create(
            name=random_name(), index=idx.key, data_type=sy.DataType.FLOAT64
        )
        with client.open_writer(stamps[0], derived.key, time_of=source.name) as w:
            w.write(derived.key, [2.0, 4.0, 6.0])
            w.commit()
        assert _times(client, derived) == [int(t) for t in stamps]
        assert list(derived.read(sy.TimeRange.MAX)) == [2.0, 4.0, 6.0]

    @pytest.mark.asyncio
    async def test_arrival_timed_async(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should stamp the writes of an async arrival_timed writer on arrival, and
        refuse a time that a script gives."""
        _, data = indexed_pair
        before = sy.Timestamp.now()
        async with await client.open_async_writer(
            before, data.key, arrival_timed=True
        ) as w:
            await w.write(data.key, [1.0, 2.0])
            await w.commit()
        after = sy.Timestamp.now()
        first, last = _times(client, data)
        assert int(before) <= first < last <= int(after)
        with pytest.raises(sy.ValidationError, match="takes its time on arrival"):
            async with await client.open_async_writer(
                sy.Timestamp.now(), data.key, arrival_timed=True
            ) as w:
                await w.write({"time": [sy.Timestamp.now()], data.key: [3.0]})
                await w.commit()

    @pytest.mark.asyncio
    async def test_time_of_async(self, client: sy.Synnax) -> None:
        """Should store the samples of an async time_of writer at the stamps of the
        source channel, and refuse a time that a script gives."""
        idx, source = create_indexed(client, sy.DataType.FLOAT64)
        stamps = seconds_linspace(1, count=2)
        client.write(stamps[0], {"time": stamps, source.key: [1.0, 2.0]})
        derived = client.channels.create(
            name=random_name(), index=idx.key, data_type=sy.DataType.FLOAT64
        )
        async with await client.open_async_writer(
            stamps[0], derived.key, time_of=source.key
        ) as w:
            await w.write(derived.key, [3.0, 4.0])
            await w.commit()
        assert _times(client, derived) == [int(t) for t in stamps]
        refused = client.channels.create(
            name=random_name(), index=idx.key, data_type=sy.DataType.FLOAT64
        )
        with pytest.raises(sy.ValidationError, match="takes its time from"):
            async with await client.open_async_writer(
                stamps[0], refused.key, time_of=source.key
            ) as w:
                await w.write({"time": stamps, refused.key: [5.0, 6.0]})
                await w.commit()

    def test_one_channel_with_time(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should store the time of a one-call write of one channel."""
        _, data = indexed_pair
        stamps = seconds_linspace(1, count=2)
        data.write(stamps[0], [1.0, 2.0], time=stamps)
        assert _times(client, data) == [int(t) for t in stamps]

    def test_one_channel_arrival_timed(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should stamp a one-call write between its start and its end."""
        _, data = indexed_pair
        before = sy.Timestamp.now()
        data.write(before, [1.0, 2.0], arrival_timed=True)
        first, last = _times(client, data)
        assert int(before) <= first < last

    def test_one_channel_with_time_and_arrival_timed(
        self, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """Should refuse a time that a script gives to an arrival_timed write."""
        _, data = indexed_pair
        now = sy.Timestamp.now()
        with pytest.raises(sy.ValidationError, match="takes its time on arrival"):
            data.write(now, [1.0], time=[now], arrival_timed=True)

    def test_dataframe_round_trip(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should write the DataFrame of a read back at the times of the read."""
        _, data = indexed_pair
        stamps = seconds_linspace(1, count=3)
        client.write(stamps[0], {"time": stamps, data.key: [1.0, 2.0, 3.0]})
        df = client.read(sy.TimeRange.MAX, [data.name]).to_df()
        _, copy = create_indexed(client, sy.DataType.FLOAT64)
        client.write(stamps[0], df.rename(columns={data.name: copy.name}))
        assert _times(client, copy) == [int(t) for t in stamps]
        assert list(copy.read(sy.TimeRange.MAX)) == [1.0, 2.0, 3.0]


@pytest.mark.framer
@pytest.mark.writer
class TestWriter:
    def test_basic_write(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should write a small amount of data to Synnax"""
        idx_ch, data_ch = indexed_pair
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND,
            channels=indexed_pair,
        ) as w:
            w.write(
                {
                    idx_ch.key: 1 * sy.TimeSpan.SECOND,
                    data_ch.key: 123.4,
                }
            )
            w.write(
                {
                    idx_ch.key: 2 * sy.TimeSpan.SECOND,
                    data_ch.key: 123.5,
                }
            )
            w.commit()
        frame = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert list(frame[idx_ch.key]) == [
            1 * sy.TimeSpan.SECOND,
            2 * sy.TimeSpan.SECOND,
        ]
        assert list(frame[data_ch.key]) == [123.4, 123.5]

    def test_write_without_start(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should start the index at its first timestamp when the writer has no start"""
        idx_ch, data_ch = indexed_pair
        with client.open_writer(channels=indexed_pair) as w:
            w.write(
                {idx_ch.key: seconds_linspace(1, count=3), data_ch.key: [1.0, 2.0, 3.0]}
            )
            w.commit()
        frame = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert frame[idx_ch.key].to_numpy()[0] == 1 * sy.TimeSpan.SECOND
        assert list(frame[data_ch.key]) == [1.0, 2.0, 3.0]

    def test_open_writer_without_channels(self, client: sy.Synnax) -> None:
        """Should fail to open a writer with no channels"""
        with pytest.raises(sy.ValidationError, match="open_writer requires channels"):
            client.open_writer()

    def test_write_by_name(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should write data by name to the Synnax cluster"""
        idx_ch, data_ch = indexed_pair
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=indexed_pair
        ) as w:
            w.write(
                pd.DataFrame(
                    {
                        idx_ch.name: [1 * sy.TimeSpan.SECOND],
                        data_ch.name: 253.2,
                    }
                )
            )
            w.write(
                pd.DataFrame(
                    {
                        idx_ch.name: [2 * sy.TimeSpan.SECOND],
                        data_ch.name: 253.3,
                    }
                )
            )
            w.commit()
        assert list(client.read(sy.TimeRange.MAX, data_ch.key)) == [253.2, 253.3]

    def test_write_by_name_sends_no_retrieves(
        self, counted_client: tuple[sy.Synnax, RetrieveCounter]
    ) -> None:
        """Should resolve channel names once when the writer opens"""
        client, counter = counted_client
        v = random_name()
        idx = client.channels.create(
            name=f"test_{v}_time", is_index=True, data_type=sy.DataType.TIMESTAMP
        )
        data = client.channels.create(
            name=f"test_{v}_data", index=idx.key, data_type=sy.DataType.FLOAT64
        )
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=[idx.name, data.name]
        ) as w:
            counter.count = 0
            for i in range(1, 101):
                w.write({idx.name: i * sy.TimeSpan.SECOND, data.name: float(i)})
                w.set_authority({data.name: 200})
            assert counter.count == 0

    def test_write_frame_unknown_channel_name(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should throw a validation error when writing to an unknown channel"""
        with client.open_writer(start=sy.Timestamp.now(), channels=indexed_pair) as w:
            data = np.random.rand(10).astype(np.float64)
            with pytest.raises(sy.ValidationError):
                w.write(pd.DataFrame({"missing": data}))

    def test_write_frame_unknown_channel_key(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should throw a validation error when writing an unknown frame by key"""
        with client.open_writer(start=sy.Timestamp.now(), channels=indexed_pair) as w:
            data = np.random.rand(10).astype(np.float64)
            with pytest.raises(sy.ValidationError):
                w.write(pd.DataFrame({123: data}))

    def test_write_frame_idx_no_timestamps(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should throw a validation error on close when writing an indexed frame
        w/o the correct timing
        """
        [idx, data_ch] = indexed_pair
        with (
            pytest.raises(
                sy.ValidationError, match="received no data for index channel"
            ),
            client.open_writer(0, [idx.key, data_ch.key]) as w,
        ):
            data = np.random.rand(10).astype(np.float64)
            w.write(pd.DataFrame({data_ch.key: data}))

    def test_arrival_timed_stamps_data_only_writer(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should stamp the writes of a writer that is open on a data channel alone."""
        idx_ch, data_ch = indexed_pair
        before = sy.Timestamp.now()
        with client.open_writer(
            start=before, channels=[data_ch.key], arrival_timed=True
        ) as w:
            data = np.random.rand(4).astype(np.float64)
            w.write({data_ch.key: data})
            w.commit()
        f = client.read(
            sy.TimeRange(before, sy.Timestamp.now() + sy.TimeSpan.SECOND), idx_ch.key
        )
        assert len(f) == 4

    def test_arrival_timed_stamps_listed_index(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should stamp the writes of a writer that is open on an index channel and its
        data channel."""
        idx_ch, data_ch = indexed_pair
        before = sy.Timestamp.now()
        with client.open_writer(
            start=before, channels=[idx_ch.key, data_ch.key], arrival_timed=True
        ) as w:
            data = np.random.rand(3).astype(np.float64)
            w.write({data_ch.key: data})
            w.commit()
        f = client.read(
            sy.TimeRange(before, sy.Timestamp.now() + sy.TimeSpan.SECOND), idx_ch.key
        )
        assert len(f) == 3

    def test_arrival_timed_refuses_given_times(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should refuse a write that holds the index channel and store nothing."""
        idx_ch, data_ch = indexed_pair
        with pytest.raises(sy.ValidationError, match="takes its time on arrival"):
            with client.open_writer(
                channels=[idx_ch.key, data_ch.key], arrival_timed=True
            ) as w:
                w.write(
                    {idx_ch.key: seconds_linspace(200, count=3), data_ch.key: [1, 2, 3]}
                )
                w.commit()
        assert len(client.read(sy.TimeRange.MAX, idx_ch.key)) == 0

    def test_arrival_timed_ignores_datetime_index(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should stamp a DataFrame with a DatetimeIndex on arrival, and not send the
        index as the time."""
        idx_ch, data_ch = indexed_pair
        before = sy.Timestamp.now()
        df = pd.DataFrame(
            {data_ch.key: np.random.rand(3).astype(np.float64)},
            index=pd.date_range("2020-01-01", periods=3, freq="s"),
        )
        with client.open_writer(
            start=before, channels=[data_ch.key], arrival_timed=True
        ) as w:
            w.write(df)
            w.commit()
        f = client.read(
            sy.TimeRange(before, sy.Timestamp.now() + sy.TimeSpan.SECOND), idx_ch.key
        )
        assert len(f) == 3

    def test_client_write_non_dict_mapping(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should write a non-dict mapping of channel names to series."""
        idx_ch, data_ch = indexed_pair
        client.write(
            1 * sy.TimeSpan.SECOND,
            MappingProxyType(
                {
                    idx_ch.name: seconds_linspace(1, count=3),
                    data_ch.name: np.array([1.0, 2.0, 3.0]),
                }
            ),
        )
        f = client.read(sy.TimeRange.MAX, data_ch.key)
        assert list(f) == [1.0, 2.0, 3.0]

    def test_client_write_channel_tuple(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should write a tuple of channels and a list of series."""
        idx_ch, data_ch = indexed_pair
        series: list[CrudeSeries] = [seconds_linspace(1, count=3), [1.0, 2.0, 3.0]]
        client.write(1 * sy.TimeSpan.SECOND, (idx_ch.key, data_ch.key), series)
        f = client.read(sy.TimeRange.MAX, data_ch.key)
        assert list(f) == [1.0, 2.0, 3.0]

    def test_client_write_frame_payload(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should write a frame payload."""
        idx_ch, data_ch = indexed_pair
        client.write(
            1 * sy.TimeSpan.SECOND,
            FramePayload(
                keys=[idx_ch.key, data_ch.key],
                series=[
                    sy.Series(seconds_linspace(1, count=3)),
                    sy.Series(np.array([1.0, 2.0, 3.0])),
                ],
            ),
        )
        f = client.read(sy.TimeRange.MAX, data_ch.key)
        assert list(f) == [1.0, 2.0, 3.0]

    def test_write_auto_commit(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should open an auto-committing writer to write data that persists after 1s"""
        idx_ch, data_ch = indexed_pair
        with client.open_writer(
            start=sy.TimeSpan.SECOND * 1, channels=indexed_pair
        ) as w:
            data = np.random.rand(3).astype(np.float64)
            w.write(
                pd.DataFrame(
                    {idx_ch.name: seconds_linspace(1, count=3), data_ch.key: data}
                )
            )
            w.write(
                pd.DataFrame(
                    {idx_ch.key: seconds_linspace(4, count=3), data_ch.name: data}
                )
            )

        f = client.read(sy.TimeRange.MAX, data_ch.key)
        assert len(f) == 6

    def test_write_bool_channel(self, client: sy.Synnax) -> None:
        """Should round-trip bool samples through a BOOLEAN channel, verifying
        bit-packed wire format and byte-packed persistence."""
        idx, bool_ch = create_indexed(client, sy.DataType.BOOLEAN)
        samples = [True, False, True, True, False, False, False, True, True]
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=[idx, bool_ch]
        ) as w:
            w.write(
                pd.DataFrame(
                    {
                        idx.name: seconds_linspace(1, count=len(samples)),
                        bool_ch.name: samples,
                    }
                )
            )
            w.commit()

        f = client.read(sy.TimeRange.MAX, bool_ch.key)
        assert len(f) == len(samples)
        assert [bool(v) for v in list(f)] == samples

    def test_write_err_on_unauthorized(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should throw an error when a writer is opened to error on unauthorized"""
        start = sy.Timestamp.now()
        w1 = client.open_writer(start=start, channels=indexed_pair, name="writer1")
        with (
            pytest.raises(sy.UnauthorizedError),
            client.open_writer(
                start=start,
                channels=indexed_pair,
                err_on_unauthorized=True,
                name="writer2",
            ),
        ):
            ...

        w1.close()

    def test_write_out_of_order_timestamps(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """Should raise a validation error when writing timestamps that are out of
        order"""
        time_ch, data_ch = indexed_pair
        with pytest.raises(sy.ValidationError, match="must be after"):
            with client.open_writer(
                start=sy.TimeSpan.SECOND,
                channels=[time_ch.key, data_ch.key],
            ) as w:
                for i in range(100):
                    time = sy.TimeSpan.SECOND * (101 - i)
                    w.write({time_ch.key: time, data_ch.key: [i]})

    def test_write_invalid_data_type(
        self,
        client: sy.Synnax,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        """Should raise a validation error when writing a series with an invalid
        data type"""
        time_ch, data_ch = indexed_pair
        with pytest.raises(sy.ValidationError, match="type"):
            with client.open_writer(
                start=sy.TimeSpan.SECOND,
                channels=[time_ch.key, data_ch.key],
                strict=True,
            ) as w:
                w.write(
                    {
                        time_ch.key: [sy.Timestamp.now()],
                        data_ch.key: sy.Series([1], data_type=sy.DataType.INT64),
                    }
                )

    @pytest.mark.asyncio
    async def test_write_persist_only_mode(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should not stream written data"""
        idx_ch, data_ch = indexed_pair
        with client.open_writer(
            start=sy.TimeSpan.SECOND * 1,
            channels=indexed_pair,
            mode=sy.WriterMode.PERSIST,
        ) as w:
            async with await client.open_async_streamer(indexed_pair) as s:
                data = np.random.rand(5).astype(np.float64)
                times = seconds_linspace(1, count=5)
                w.write(pd.DataFrame({idx_ch.key: times, data_ch.key: data}))
                with pytest.raises(TimeoutError):
                    async with asyncio.timeout(0.2):
                        await s.read()

    def test_write_persist_behind_live_writer(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should fill a gap before the session of a live writer"""
        idx_ch, data_ch = indexed_pair
        channels = [idx_ch.key, data_ch.key]
        start = 10 * sy.TimeSpan.SECOND
        with client.open_writer(start=start, channels=channels) as live:
            live.write(
                {idx_ch.key: seconds_linspace(10, count=2), data_ch.key: [10.0, 11.0]}
            )
            live.commit()
            client.write(
                1 * sy.TimeSpan.SECOND,
                {idx_ch.key: seconds_linspace(1, count=2), data_ch.key: [1.0, 2.0]},
            )
            live.write({idx_ch.key: seconds_linspace(12, count=1), data_ch.key: [12.0]})
            live.commit()
        assert list(client.read(sy.TimeRange.MAX, data_ch.key)) == [
            1.0,
            2.0,
            10.0,
            11.0,
            12.0,
        ]

    def test_write_persist_inside_live_writer(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should fail to open a persist writer in the session of a live writer"""
        idx_ch, data_ch = indexed_pair
        channels = [idx_ch.key, data_ch.key]
        with client.open_writer(start=10 * sy.TimeSpan.SECOND, channels=channels):
            with pytest.raises(sy.UnauthorizedError, match="cannot access time range"):
                client.open_writer(
                    start=15 * sy.TimeSpan.SECOND,
                    channels=channels,
                    mode=sy.WriterMode.PERSIST,
                )

    def test_write_persist_stream_regression(self, client: sy.Synnax) -> None:
        """Should work"""
        idx, data = create_indexed(client, "float64")
        # Write some data
        start = sy.Timestamp.now()
        with client.open_writer(start, [idx.key, data.key]) as w:
            w.write({idx.key: [start], data.key: [1]})

        # Read the data
        next_start = start + 5 * sy.TimeSpan.MILLISECOND
        f = client.read(
            sy.TimeRange(start - 5 * sy.TimeSpan.MILLISECOND, next_start), data.key
        )
        assert len(f) == 1

        data_2 = client.channels.create(
            name=random_name(),
            data_type="float64",
            index=idx.key,
        )
        data_3 = client.channels.create(
            name=random_name(),
            data_type="float64",
            index=idx.key,
        )
        with client.open_writer(
            next_start, [idx.key, data.key, data_2.key, data_3.key]
        ) as w:
            w.write(
                {idx.key: [next_start], data.key: [1], data_2.key: [2], data_3.key: [3]}
            )

        tr = sy.TimeRange(
            start - 5 * sy.TimeSpan.MILLISECOND,
            next_start + 5 * sy.TimeSpan.MILLISECOND,
        )
        f = client.read(tr, data_2.key)
        assert len(f) == 1
        f2 = client.read(tr, [data.key, data_2.key, data_3.key])
        assert len(f2[data.key]) == 2
        assert len(f2[data_2.key]) == 1
        assert len(f2[data_3.key]) == 1

    def test_commit_result_reports_commit_without_control(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        start = sy.TimeSpan.SECOND * 1
        idx_ch, data_ch = indexed_pair

        def frame(second: int) -> pd.DataFrame:
            return pd.DataFrame(
                {
                    idx_ch.key: [sy.Timestamp(sy.TimeSpan.SECOND * second)],
                    data_ch.key: np.random.rand(1).astype(np.float64),
                }
            )

        with client.open_writer(
            start=start,
            channels=indexed_pair,
            authorities=100,
            enable_auto_commit=False,
        ) as low:
            low.write(frame(1))
            # The acknowledged command orders the write before the next writer opens.
            low.set_authority(100)
            with client.open_writer(
                start=start, channels=indexed_pair, authorities=200
            ):
                assert not low.commit_result().authorized
            low.write(frame(2))
            granted = low.commit_result()
            assert granted.authorized
            assert granted.end == 2 * sy.TimeSpan.SECOND.nanoseconds + 1

    def test_commit_result_reports_moved_samples(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """Should report the samples that the Core stored after those of a writer whose
        timestamps are later, at one commit only."""
        idx, data = indexed_pair
        second = sy.TimeSpan.SECOND
        now = sy.TimeStamp.now()
        with client.open_writer(
            second, indexed_pair, authorities=100, enable_auto_commit=False
        ) as behind:
            with client.open_writer(second, indexed_pair, authorities=200) as ahead:
                ahead.write({idx.key: now + 5 * second, data.key: 1.0})
                ahead.commit()
            behind.write({idx.key: now + 3 * second, data.key: 2.0})
            (moved,) = behind.commit_result().moved
            assert moved.key == data.key
            assert moved.count == 1
            assert moved.largest == sy.TimeSpan(2 * second.nanoseconds + 1)
            behind.write({idx.key: now + 6 * second, data.key: 3.0})
            assert behind.commit_result().moved == []
        stamps = client.read(sy.TimeRange.MAX, idx.key)
        assert [int(stamp) - int(now) for stamp in stamps] == [
            5 * second.nanoseconds,
            5 * second.nanoseconds + 1,
            6 * second.nanoseconds,
        ]

    def test_commit_result_stream_ended_during_commit(self) -> None:
        transport = _EndableTransport()
        writer = _open_endable(transport)
        transport.end.ended = True
        with pytest.raises(EOF):
            writer.commit_result()

    def test_commit_result_writer_closed(self) -> None:
        writer = _open_endable(_EndableTransport())
        writer.close()
        with pytest.raises(sy.WriterClosed):
            writer.commit_result()

    def test_set_authority(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        _assert_authority_change(
            client,
            indexed_pair,
            lambda w, idx_ch, data_ch: w.set_authority(
                {data_ch.key: 255, idx_ch.key: 255}
            ),
        )

    def test_set_authority_data_channel_only(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """A per-channel authority change naming only a data channel must also
        cover its index, since a data sample cannot be written without its
        timestamp."""
        _assert_authority_change(
            client,
            indexed_pair,
            lambda w, idx_ch, data_ch: w.set_authority({data_ch.key: 255}),
        )

    def test_set_authority_by_name(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        _assert_authority_change(
            client,
            indexed_pair,
            lambda w, idx_ch, data_ch: w.set_authority(
                {data_ch.name: 255, idx_ch.name: 255}
            ),
        )

    def test_set_authority_by_name_data_channel_only(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """The by-name form of a per-channel authority change naming only a
        data channel must also cover its index."""
        _assert_authority_change(
            client,
            indexed_pair,
            lambda w, idx_ch, data_ch: w.set_authority({data_ch.name: 255}),
        )

    def test_set_authority_by_name_value_data_channel_only(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """The (name, value) form of a per-channel authority change naming only
        a data channel must also cover its index."""
        _assert_authority_change(
            client,
            indexed_pair,
            lambda w, idx_ch, data_ch: w.set_authority(data_ch.name, authority=255),
        )

    def test_set_authority_by_name_value(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        def change(w: sy.Writer, idx_ch: sy.Channel, data_ch: sy.Channel) -> None:
            w.set_authority(data_ch.name, authority=255)
            w.set_authority(idx_ch.name, authority=255)

        _assert_authority_change(client, indexed_pair, change)

    def test_writer_overlap_err(
        self,
        client: sy.Synnax,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        idx_ch, data_ch = indexed_pair
        start = sy.TimeSpan.SECOND * 30
        with client.open_writer(start=start, channels=indexed_pair) as w:
            w.write(
                {
                    idx_ch.key: seconds_linspace(30, count=10),
                    data_ch.key: np.random.rand(10).astype(np.float64),
                }
            )

        with (
            pytest.raises(sy.ValidationError),
            client.open_writer(
                start=start + sy.TimeSpan.SECOND * 3, channels=indexed_pair
            ),
        ):
            ...

    def test_close_raises_dropped_samples(
        self,
        client: sy.Synnax,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        """Should raise a SamplesDroppedError on close when nothing stamps the index of
        the written samples."""
        _, data_ch = indexed_pair
        with (
            pytest.raises(
                sy.SamplesDroppedError,
                match=f'channel "{data_ch.name}": count 40: dropped samples',
            ),
            client.open_writer(start=sy.TimeSpan.SECOND, channels=[data_ch.key]) as w,
        ):
            w.write(data_ch.key, np.random.rand(40).astype(np.float64))
            w.commit()
        assert len(client.read(sy.TimeRange.MAX, data_ch.key)) == 0

    def test_store_samples_written_before_their_stamps(
        self,
        client: sy.Synnax,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        """Should store each sample of each channel that a writer sends before another
        writer sends its stamp at that stamp."""
        idx_ch, data_ch = indexed_pair
        text_ch = client.channels.create(
            name=f"{data_ch.name}_text", index=idx_ch.key, data_type=sy.DataType.STRING
        )
        values = list(range(10))
        with client.open_writer(
            start=sy.TimeSpan.SECOND, channels=[data_ch.key, text_ch.key]
        ) as data_w:
            data_w.write(
                {
                    data_ch.key: np.array(values, dtype=np.float64),
                    text_ch.key: [f"s{v}" for v in values],
                }
            )
            with client.open_writer(
                start=sy.TimeSpan.SECOND, channels=[idx_ch.key]
            ) as idx_w:
                idx_w.write(
                    idx_ch.key,
                    sy.Series(
                        [int((1 + v) * sy.TimeSpan.SECOND) for v in values],
                        data_type=sy.DataType.TIMESTAMP,
                    ),
                )
                idx_w.commit()
            data_w.commit()
        for v in values:
            start = sy.TimeStamp((1 + v) * sy.TimeSpan.SECOND)
            fr = client.read(
                sy.TimeRange(start, start + sy.TimeSpan.SECOND),
                [data_ch.key, text_ch.key],
            )
            assert list(fr[data_ch.key]) == [v]
            assert list(fr[text_ch.key]) == [f"s{v}"]

    def test_set_authority_on_all_channels(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        _assert_authority_change(
            client, indexed_pair, lambda w, idx_ch, data_ch: w.set_authority(255)
        )

    def test_writer_close_idempotency(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should allow the caller to call close() as many times as they want"""
        idx_ch, data_ch = indexed_pair
        w = client.open_writer(start=1 * sy.TimeSpan.SECOND, channels=indexed_pair)
        w.write(
            {
                idx_ch.key: 2 * sy.TimeSpan.SECOND,
                data_ch.key: 123.5,
            }
        )
        w.commit()
        w.close()
        w.close()
        w.close()

    def test_write_string_channel(self, client: sy.Synnax) -> None:
        """Should write and read persisted string data"""
        f = _write_variable(client, sy.DataType.STRING, ["hello", "world"])
        assert list(f) == ["hello", "world"]

    def test_write_data_frame_text_and_nullable_columns(
        self, client: sy.Synnax
    ) -> None:
        """Should write a DataFrame whose columns pandas holds as text and as nullable
        integers to channels of those types"""
        idx, text = create_indexed(client, sy.DataType.STRING)
        ints = client.channels.create(
            name=random_name(), index=idx.key, data_type=sy.DataType.INT64
        )
        df = pd.DataFrame(
            {
                idx.name: seconds_linspace(1, count=2),
                text.name: pd.Series(["hello", "world"], dtype="string"),
                ints.name: pd.Series([1, 2], dtype="Int64"),
            }
        )
        client.write(1 * sy.TimeSpan.SECOND, df)
        f = client.read(sy.TimeRange.MAX, [text.key, ints.key])
        assert list(f[text.key]) == ["hello", "world"]
        assert list(f[ints.key]) == [1, 2]

    @pytest.mark.parametrize("dtype", ["str", "string", "object"])
    def test_write_frame_of_data_frame_text_and_nullable_columns(
        self, client: sy.Synnax, dtype: str
    ) -> None:
        """Should write a Frame built from a DataFrame with text, nullable integer,
        and JSON-bound text columns through a writer and client.write"""
        idx = client.channels.create(
            name=random_name(), is_index=True, data_type=sy.DataType.TIMESTAMP
        )
        text, ints, js = (
            client.channels.create(name=random_name(), index=idx.key, data_type=dt)
            for dt in (sy.DataType.STRING, sy.DataType.INT64, sy.DataType.JSON)
        )

        def frame(start: int) -> sy.Frame:
            df = pd.DataFrame(
                {
                    idx.name: seconds_linspace(start, count=2),
                    text.name: pd.Series(["hello", "world"], dtype=dtype),
                    ints.name: pd.Series([1, 2], dtype="Int64"),
                    js.name: pd.Series(["a", "b"], dtype=dtype),
                }
            )
            return sy.Frame(df)

        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND,
            channels=[idx.key, text.key, ints.key, js.key],
            suppress_warnings=True,
        ) as w:
            w.write(frame(1))
            w.commit()
        client.write(3 * sy.TimeSpan.SECOND, frame(3))
        f = client.read(sy.TimeRange.MAX, [text.key, ints.key, js.key])
        assert list(f[text.key]) == ["hello", "world"] * 2
        assert list(f[ints.key]) == [1, 2] * 2
        assert list(f[js.key]) == ["a", "b"] * 2

    @pytest.mark.parametrize("how", ["data_frame", "frame_of_df", "frame_of_dict"])
    def test_write_back_json_channels_read_to_data_frame(
        self, client: sy.Synnax, how: str
    ) -> None:
        """Should write back a DataFrame read from JSON channels whose samples are
        arrays, numbers, nulls, or a mix of objects and strings, as a DataFrame, a
        Frame of it, or a Frame of NumPy arrays. A Frame has no channel types, so it
        cannot tell a null among scalars from a missing value."""
        samples: list[list[Any]] = [
            [[1, 2], [3], []],
            [1, 2, 3],
            [{"a": 1}, "b", 2],
            [{"a": 1}, None, [3]],
        ]
        if how == "data_frame":
            samples += [[1, None, 2.5], ["a", None, "b"]]

        def create() -> tuple[sy.Channel, list[sy.Channel]]:
            idx = client.channels.create(
                name=random_name(), is_index=True, data_type=sy.DataType.TIMESTAMP
            )
            return idx, [
                client.channels.create(
                    name=random_name(), index=idx.key, data_type=sy.DataType.JSON
                )
                for _ in samples
            ]

        src_idx, src = create()
        dst_idx, dst = create()
        data: dict[sy.channel.Key, CrudeSeries] = {
            src_idx.key: seconds_linspace(1, count=3)
        }
        data.update({ch.key: s for ch, s in zip(src, samples, strict=True)})
        client.write(1 * sy.TimeSpan.SECOND, data)
        read = client.read(sy.TimeRange.MAX, [src_idx.key, *(c.key for c in src)])
        pairs = zip([src_idx, *src], [dst_idx, *dst], strict=True)
        names = {a.name: b.name for a, b in pairs}
        df = read.to_df().reset_index().rename(columns=names)
        written: pd.DataFrame | sy.Frame = df
        if how == "frame_of_df":
            written = sy.Frame(df)
        elif how == "frame_of_dict":
            cols: dict[sy.channel.Key, pd.Series | np.ndarray] = {
                dst_idx.key: df[dst_idx.name]
            }
            cols.update({ch.key: df[ch.name].to_numpy() for ch in dst})
            written = sy.Frame(cols)
        client.write(1 * sy.TimeSpan.SECOND, written)
        f = client.read(sy.TimeRange.MAX, [c.key for c in dst])
        for ch, s in zip(dst, samples, strict=True):
            assert list(f[ch.key]) == s

    @pytest.mark.parametrize(
        "values", [[[1, 2], [3]], [[1, 2], None], [{"a": 1}, None]]
    )
    def test_write_json_arrays_to_single_key(
        self, client: sy.Synnax, values: list[CrudeSeries]
    ) -> None:
        """Should write a list of lists or of JSON nulls for one JSON channel as its
        samples"""
        _, js = create_indexed(client, sy.DataType.JSON)
        with client.open_writer(
            start=sy.Timestamp.now(), channels=[js.key], arrival_timed=True
        ) as w:
            w.write(js.key, values)
            w.commit()
        assert list(client.read(sy.TimeRange.MAX, js.key)) == values

    def test_write_json_channel(self, client: sy.Synnax) -> None:
        """Should write and read persisted JSON data"""
        samples: list[dict[str, str | int]] = [{"key": "value"}, {"num": 42}]
        f = _write_variable(client, sy.DataType.JSON, samples)
        assert len(f) == 2
        assert f[0] == {"key": "value"}
        assert f[1] == {"num": 42}

    def test_write_mixed_fixed_and_variable(self, client: sy.Synnax) -> None:
        """Should write fixed and variable channels sharing an index"""
        idx, float_ch = create_indexed(client, sy.DataType.FLOAT64)
        str_ch = client.channels.create(
            name=random_name(),
            index=idx.key,
            data_type=sy.DataType.STRING,
        )
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND,
            channels=[idx.key, float_ch.key, str_ch.key],
        ) as w:
            w.write(
                {
                    idx.key: seconds_linspace(1, count=3),
                    float_ch.key: np.array([1.1, 2.2, 3.3], dtype=np.float64),
                    str_ch.key: ["a", "b", "c"],
                }
            )
            w.commit()
        f = client.read(sy.TimeRange.MAX, [float_ch.key, str_ch.key])
        assert len(f[float_ch.key]) == 3
        assert list(f[str_ch.key]) == ["a", "b", "c"]

    def test_write_string_with_newlines(self, client: sy.Synnax) -> None:
        """Should persist strings containing newlines correctly"""
        samples = ["line1\nline2", "no newline"]
        f = _write_variable(client, sy.DataType.STRING, samples)
        assert list(f) == ["line1\nline2", "no newline"]


async def _write_one(w: AsyncWriter, idx: sy.Channel, data: sy.Channel) -> None:
    await w.write({idx.key: 1 * sy.TimeSpan.SECOND, data.key: 1.5})


@pytest.mark.framer
@pytest.mark.writer
@pytest.mark.asyncio
class TestAsyncWriter:
    async def test_write_formats(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should store the samples of each form of write."""
        idx, data = indexed_pair
        stamps = [i * sy.TimeSpan.SECOND for i in range(1, 5)]
        async with await client.open_async_writer(
            stamps[0], [idx.key, data.key], enable_auto_commit=False
        ) as w:
            await w.write({idx.name: stamps[0], data.name: 1.0})
            await w.write([idx.key, data.key], [stamps[1], 2.0])
            await w.write(pd.DataFrame({idx.key: [stamps[2]], data.key: [3.0]}))
            await w.write(
                sy.Frame(
                    [idx.name, data.name],
                    [sy.Series(seconds_linspace(4, count=1)), sy.Series([4.0])],
                )
            )
            result = await w.commit_result()
            assert result.authorized
            assert result.end == stamps[3].nanoseconds + 1
            assert result.moved == []
        assert list(client.read(sy.TimeRange.MAX, data.key)) == [1, 2, 3, 4]

    async def test_set_authority(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should take and give back control with each form of set_authority."""
        idx, data = indexed_pair
        async with (
            await client.open_async_writer(
                sy.TimeSpan.SECOND,
                indexed_pair,
                authorities=100,
                enable_auto_commit=False,
            ) as w,
            await client.open_async_writer(
                sy.TimeSpan.SECOND, indexed_pair, authorities=200
            ),
        ):
            await _write_one(w, idx, data)
            assert not (await w.commit_result()).authorized
            await w.set_authority(255)
            await _write_one(w, idx, data)
            assert (await w.commit_result()).authorized
            await w.set_authority(data.name, authority=100)
            await w.set_authority({idx.key: 100})

    async def test_rejected_write(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should raise the error of the Core on a later call and on close."""
        idx, data = indexed_pair
        w = await client.open_async_writer(sy.TimeSpan.SECOND, indexed_pair)
        await w.write({idx.key: 5 * sy.TimeSpan.SECOND, data.key: 1.0})
        await _write_one(w, idx, data)
        with pytest.raises(sy.ValidationError, match="must be after"):
            await w.commit()
        with pytest.raises(sy.ValidationError, match="must be after"):
            await w.close()

    async def test_err_on_unauthorized(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should fail to open when another writer controls a channel."""
        async with await client.open_async_writer(sy.TimeSpan.SECOND, indexed_pair):
            with pytest.raises(sy.UnauthorizedError):
                await client.open_async_writer(
                    sy.TimeSpan.SECOND, indexed_pair, err_on_unauthorized=True
                )


class _NextChannelUnaryClient(SlowUnaryClient):
    """Answers each request with a channel of the next key."""

    def __init__(self) -> None:
        super().__init__()
        self._key = 0

    @override
    def send[Q: BaseModel, R: BaseModel](
        self,
        target: str,
        req: Q,
        res_t: type[R],
        *,
        params: dict[str, str] | None = None,
    ) -> R:
        super().send(target, req, res_t, params=params)
        self._key += 1
        ch = {"key": self._key, "name": f"ch{self._key}", "data_type": "float64"}
        return res_t.model_validate({"channels": [ch]})


class _HeldUnaryClient(SlowUnaryClient):
    """Holds each retrieve after the first one until release is set."""

    def __init__(self) -> None:
        super().__init__()
        self.started = threading.Event()
        self.release = threading.Event()

    @override
    def send[Q: BaseModel, R: BaseModel](
        self,
        target: str,
        req: Q,
        res_t: type[R],
        *,
        params: dict[str, str] | None = None,
    ) -> R:
        if self.answers:
            self.started.set()
            assert self.release.wait(timeout=5)
        return super().send(target, req, res_t, params=params)


class _WriterServer:
    """Answers a writer on channel 1 as the Core does. It rejects a write of a negative
    sample.
    """

    def __init__(self, delay: float) -> None:
        self._delay = delay
        self._codec = FrameCodec()
        self._codec.update(keys=[1], data_types=[sy.DataType.FLOAT64])
        self.written: list[float] = []
        self.frames: list[FramePayload] = []
        self.commands: list[dict[str, Any]] = []
        self.rejected = asyncio.Event()
        self.closed = asyncio.Event()

    async def handle(self, ws: ServerConnection) -> None:
        # A writer that failed closes the connection without reading the close reply.
        with suppress(ConnectionClosed):
            await self._serve(ws)
        await ws.wait_closed()
        self.closed.set()

    async def _serve(self, ws: ServerConnection) -> None:
        # A blocking client reads a payload in every message.
        await self._send(ws, {"type": "open", "payload": self._response(0)})
        async for msg in ws:
            assert isinstance(msg, bytes)
            if msg[0] == HIGH_PERF_SPECIAL_CHAR:
                frame = self._codec.decode(msg, offset=1)
                self.frames.append(frame)
                values = frame.series[0].to_numpy().tolist()
                self.written.extend(values)
                if min(values) < 0:
                    await self._reply(ws, 1, error="negative sample")
                    self.rejected.set()
                continue
            req = json.loads(msg[1:])
            if req["type"] == "close":
                await self._send(ws, {"type": "close", "payload": self._response(0)})
                break
            payload = req["payload"]
            self.commands.append(payload)
            if payload["command"] != 0:
                await asyncio.sleep(self._delay)
            await self._reply(ws, payload["command"])

    async def _reply(
        self, ws: ServerConnection, command: int, *, error: str | None = None
    ) -> None:
        payload = self._response(command, error)
        await self._send(ws, {"type": "data", "payload": payload})

    def _response(self, command: int, error: str | None = None) -> dict[str, Any]:
        return {
            "command": command,
            "end": len(self.written),
            "err": {"type": "nil" if error is None else "unknown", "data": error},
            "authorized": True,
            "clocks": [9] if command == 0 else None,
        }

    async def _send(self, ws: ServerConnection, msg: dict[str, Any]) -> None:
        await ws.send(bytes([LOW_PERF_SPECIAL_CHAR]) + json.dumps(msg).encode())


@asynccontextmanager
async def _serve(
    handle: Callable[[ServerConnection], Awaitable[None]],
    unary: UnaryClient | None = None,
) -> AsyncGenerator[sy.framer.Client]:
    async with serve(handle, "127.0.0.1", 0) as server:
        url = URL(host="127.0.0.1", port=next(iter(server.sockets)).getsockname()[1])
        yield framer_client(
            stream_client=WebsocketClient(
                encoder=JSONCodec(), registry=Registry(), base_url=url
            ),
            async_client=AsyncWebsocketClient(
                encoder=JSONCodec(), registry=Registry(), base_url=url
            ),
            unary=unary or SlowUnaryClient(),
        )


@asynccontextmanager
async def _serve_hung(*, answer_open: bool) -> AsyncGenerator[sy.framer.Client]:
    """Serves a Core that stops reading its socket at the open of the writer."""
    done = asyncio.Event()

    async def handle(ws: ServerConnection) -> None:
        core = _WriterServer(0)
        await core._send(ws, {"type": "open"})
        await ws.recv()
        ws.transport.pause_reading()
        if answer_open:
            await core._reply(ws, 0)
        await done.wait()
        ws.transport.abort()

    async with _serve(handle) as client:
        try:
            yield client
        finally:
            done.set()


@asynccontextmanager
async def _serve_writer(
    *, delay: float = 0, unary: UnaryClient | None = None
) -> AsyncGenerator[tuple[sy.framer.Client, _WriterServer]]:
    handler = _WriterServer(delay)
    async with _serve(handler.handle, unary) as client:
        yield client, handler


_TIMED_CHANNELS = [
    Payload(key=1, name="a", data_type=sy.DataType.FLOAT64, index=4),
    Payload(key=2, name="b", data_type=sy.DataType.FLOAT64, index=5),
    Payload(key=3, name="source", data_type=sy.DataType.FLOAT64, index=4),
]


@pytest.mark.framer
@pytest.mark.writer
@pytest.mark.asyncio
class TestWriterTimeOptions:
    """Specs that need no Core."""

    @pytest.mark.parametrize("is_async", [False, True])
    @pytest.mark.parametrize(
        ("options", "sent"),
        [
            ({}, {"arrival_timed": False}),
            (
                {"time_groups": [["a"], [2]]},
                {"arrival_timed": False, "time_groups": [[1], [2]]},
            ),
            (
                {"time_groups": [["a", _TIMED_CHANNELS[1]]], "arrival_timed": True},
                {"arrival_timed": True, "time_groups": [[1, 2]]},
            ),
            ({"time_of": "source"}, {"arrival_timed": False, "time_of": 3}),
            ({"time_of": 3}, {"arrival_timed": False, "time_of": 3}),
        ],
    )
    async def test_open(
        self, is_async: bool, options: dict[str, Any], sent: dict[str, Any]
    ) -> None:
        """Should send each option with keys, leave out the ones not given, and look up
        every channel in one request."""
        unary = ChannelUnaryClient(_TIMED_CHANNELS)
        async with _serve_writer(unary=unary) as (client, server):
            if is_async:
                w = await client.open_async_writer(channels=[1, "b"], **options)
                await w.close()
            else:

                def open_and_close() -> None:
                    client.open_writer(channels=[1, "b"], **options).close()

                # The server shares the loop, so a call that blocks runs off it.
                await asyncio.to_thread(open_and_close)
        config = server.commands[0]["config"]
        assert config["keys"] == [1, 2]
        times = ("time_groups", "arrival_timed", "time_of")
        assert {k: config[k] for k in times if k in config} == sent
        assert len(unary.requests) == 1

    async def test_one_call_write_arrival_timed(self) -> None:
        """Should open a one-call write with arrival_timed and send the samples."""
        async with _serve_writer() as (client, server):
            await asyncio.to_thread(
                client.write, sy.Timestamp(1), 1, [1.0, 2.0], arrival_timed=True
            )
        assert server.commands[0]["config"]["arrival_timed"] is True
        assert server.written == [1, 2]

    @pytest.mark.parametrize("data", [([1], [[1.0]]), ({1: [1.0]},)])
    async def test_time_of_several_channels(self, data: tuple[Any, ...]) -> None:
        """Should refuse time beside a list or a mapping, before the writer opens."""
        async with _serve_writer() as (client, server):
            with pytest.raises(sy.ValidationError, match="only for a write of one"):
                client.write(sy.Timestamp(1), *data, time=[sy.Timestamp(1)])
        assert server.commands == []


@pytest.mark.framer
@pytest.mark.writer
@pytest.mark.asyncio
class TestAsyncWriterLoop:
    """Specs that need no Core."""

    async def test_open_without_channels(self) -> None:
        """Should refuse to open with no channels."""
        async with _serve_writer() as (client, _):
            with pytest.raises(sy.ValidationError, match="requires channels"):
                await client.open_async_writer()

    async def test_slow_channel_retrieve(self) -> None:
        """Should keep the event loop running while the open, a write, and a
        set_authority retrieve a channel, and retrieve a name once."""
        unary = SlowUnaryClient()
        async with _serve_writer(unary=unary) as (client, server):
            w = await client.open_async_writer(channels=1)
            assert unary.answers == [True]
            await w.write("slow", 1.0)
            assert unary.answers == [True] * 2
            await w.write("slow", 2.0)
            await w.set_authority("slow", authority=5)
            assert unary.answers == [True] * 2
            await w.set_authority({"other": 6})
            assert unary.answers == [True] * 3
            await w.close()
        assert server.written == [1, 2]
        configs = [c["config"] for c in server.commands[1:]]
        assert [(c["keys"], c["authorities"]) for c in configs] == [
            ([1], [5]),
            ([1], [6]),
        ]

    async def test_time(self) -> None:
        """Should send the time of a write under the clock in the reply to the open,
        with no retrieve of a channel named time."""
        unary = SlowUnaryClient()
        async with (
            _serve_writer(unary=unary) as (client, server),
            await client.open_async_writer(channels=1) as w,
        ):
            await w.write({"time": [5, 6], 1: [1.0, 2.0]})
            await w.commit()
        assert unary.answers == [True]
        (frame,) = server.frames
        assert frame.keys == [1, 9]
        assert frame.series[1].to_numpy().astype("int64").tolist() == [5, 6]

    async def test_time_of_a_blocking_writer(self) -> None:
        """Should send the time of a write under the clock in the reply to the open."""

        def write(client: sy.framer.Client) -> None:
            with client.open_writer(channels=1) as w:
                w.write({"time": [5], 1: [1.0]})
                w.commit()

        async with _serve_writer() as (client, server):
            await asyncio.to_thread(write, client)
        (frame,) = server.frames
        assert frame.keys == [1, 9]

    async def test_time_of_one_call(self) -> None:
        """Should leave the time out of the channels that a one-call write opens."""
        async with _serve_writer() as (client, server):
            await asyncio.to_thread(lambda: client.write(5, {"time": [5], 1: [1.0]}))
        assert server.commands[0]["config"]["keys"] == [1]
        (frame,) = server.frames
        assert frame.keys == [1, 9]

    async def test_slow_reply(self) -> None:
        """Should keep the event loop running while the Core commits. The server shares
        the loop, so it cannot answer a call that blocks."""
        async with (
            _serve_writer(delay=0.5) as (client, _),
            await client.open_async_writer(channels=1) as w,
        ):
            await w.write(1, [1.0, 2.0])
            assert await w.commit() == 2

    async def test_strict(self) -> None:
        """Should refuse samples of another data type, and stay usable."""
        async with (
            _serve_writer() as (client, server),
            await client.open_async_writer(channels=1, strict=True) as w,
        ):
            with pytest.raises(sy.ValidationError, match="Data type"):
                await w.write(1, sy.Series([1], data_type=sy.DataType.INT64))
            await w.write(1, [1.0])
            await w.commit()
        assert server.written == [1]

    async def test_conversion_warning(self) -> None:
        """Should warn at the line of the caller when a write converts samples, also
        when the write retrieves a channel."""
        async with (
            _serve_writer() as (client, _),
            await client.open_async_writer(channels=1, suppress_warnings=False) as w,
        ):
            for ch in (1, "slow"):
                with pytest.warns(UserWarning, match="channel expects type") as caught:
                    await w.write(ch, sy.Series([1], data_type=sy.DataType.INT64))
                assert [c.filename for c in caught] == [__file__]

    async def test_write_to_other_channel(self) -> None:
        """Should refuse a name of a channel that the writer does not hold, and keep the
        event loop running while it retrieves the channel."""
        unary = _NextChannelUnaryClient()
        async with (
            _serve_writer(unary=unary) as (client, server),
            await client.open_async_writer(channels=1) as w,
        ):
            with pytest.raises(sy.ValidationError, match="extra keys"):
                await w.write("other", 1.0)
        assert all(unary.answers)
        assert server.written == []

    async def test_drop_extra_columns(self) -> None:
        """Should drop a column that names no channel of the writer, send the other
        columns, and retrieve the name once."""
        unary = _NextChannelUnaryClient()
        async with (
            _serve_writer(unary=unary) as (client, server),
            await client.open_async_writer(channels=1, err_on_extra_chans=False) as w,
        ):
            await w.write(sy.Frame([1, "other"], [sy.Series([1.0]), sy.Series([9.0])]))
            assert unary.answers == [True] * 2
            await w.write(pd.DataFrame({1: [2.0], "other": [9.0]}))
            await w.commit()
        assert unary.answers == [True] * 2
        assert server.written == [1, 2]

    async def test_refuse_extra_columns(self) -> None:
        """Should refuse a frame with a column that names no channel of the writer, and
        stay usable."""
        async with (
            _serve_writer(unary=_NextChannelUnaryClient()) as (client, server),
            await client.open_async_writer(channels=1) as w,
        ):
            with pytest.raises(sy.ValidationError, match="was not provided"):
                await w.write(pd.DataFrame({1: [1.0], "other": [9.0]}))
            await w.write(1, 2.0)
            await w.commit()
        assert server.written == [2]

    async def test_rejected_write(self) -> None:
        """Should raise the error of the Core on the next write, each later call, and
        close, and free the connection."""
        async with _serve_writer() as (client, server):
            w = await client.open_async_writer(channels=1)
            await w.write(1, [-1.0])
            await server.rejected.wait()
            with pytest.raises(Exception, match="negative sample"):
                # The reply can still be on its way through the socket.
                async with asyncio.timeout(5):
                    while True:
                        await w.write(1, [1.0])
            for call in (w.commit, w.close, w.close):
                with pytest.raises(Exception, match="negative sample"):
                    await call()
            async with asyncio.timeout(5):
                await server.closed.wait()

    async def test_close_raises_rejected_write(self) -> None:
        """Should raise an error that no call has read yet when the context ends."""
        async with _serve_writer() as (client, _):
            with pytest.raises(Exception, match="negative sample"):
                async with await client.open_async_writer(channels=1) as w:
                    await w.write(1, [-1.0])

    async def test_exception_in_context(self) -> None:
        """Should close the writer and raise the exception of the caller."""
        async with _serve_writer() as (client, server):
            with pytest.raises(KeyError):
                async with await client.open_async_writer(channels=1) as w:
                    raise KeyError
            async with asyncio.timeout(5):
                await server.closed.wait()
            await w.close()
            for call in (w.commit(), w.write(1, 1.0), w.set_authority(1)):
                with pytest.raises(sy.WriterClosed):
                    await call

    @pytest.mark.parametrize("command", ["commit", "commit_result", "set_authority"])
    async def test_canceled_call(self, command: str) -> None:
        """Should refuse each call after a canceled one that has a reply, and still
        close."""
        async with _serve_writer(delay=0.5) as (client, server):
            w = await client.open_async_writer(channels=1)
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(0.05):
                    await (
                        w.set_authority(1)
                        if command == "set_authority"
                        else getattr(w, command)()
                    )
            for call in (w.commit(), w.write(1, 1.0), w.set_authority(1)):
                with pytest.raises(RuntimeError, match="has not finished"):
                    await call
            async with asyncio.timeout(5):
                await w.close()
                await server.closed.wait()

    async def test_canceled_write(self) -> None:
        """Should stay usable after a write that is canceled at each of its waits."""
        unary = _HeldUnaryClient()
        async with (
            _serve_writer(unary=unary) as (client, server),
            await client.open_async_writer(channels=1) as w,
        ):
            retrieving = asyncio.create_task(w.write("slow", 1.0))
            assert await asyncio.to_thread(unary.started.wait, 5)
            reading = asyncio.create_task(w.write(1, 2.0))
            retrieving.cancel()
            with pytest.raises(asyncio.CancelledError):
                await retrieving
            with pytest.raises(RuntimeError, match="has not finished"):
                await reading
            sent = asyncio.create_task(w.write(1, 3.0))
            await asyncio.sleep(0)
            sent.cancel()
            with pytest.raises(asyncio.CancelledError):
                await sent
            await w.write(1, 4.0)
            unary.release.set()
            await w.commit()
        assert server.written == [3, 4]

    async def test_concurrent_call(self) -> None:
        """Should refuse a call while another one runs, and finish the first."""
        async with (
            _serve_writer(delay=0.2) as (client, server),
            await client.open_async_writer(channels=1) as w,
        ):
            await w.write(1, 1.0)
            first = asyncio.create_task(w.commit())
            await asyncio.sleep(0.05)
            with pytest.raises(RuntimeError, match="has not finished"):
                await w.write(1, 2.0)
            assert await first == 1
            await w.write(1, 3.0)
        assert server.written == [1, 3]

    @pytest.mark.parametrize("cancel", [False, True])
    @pytest.mark.parametrize("command", ["commit", "set_authority"])
    async def test_close_during_call(self, command: str, *, cancel: bool) -> None:
        """Should free the connection when close runs while another task waits in a
        call, also right after a cancel of that task."""
        async with _serve_writer(delay=0.2) as (client, server):
            w = await client.open_async_writer(channels=1)
            waiting: asyncio.Task[object] = asyncio.create_task(
                w.commit() if command == "commit" else w.set_authority(1)
            )
            await asyncio.sleep(0.05)
            if cancel:
                waiting.cancel()
            async with asyncio.timeout(5):
                closing = asyncio.create_task(w.close())
                await asyncio.sleep(0)
                with pytest.raises(sy.WriterClosed):
                    await w.write(1, 1.0)
                await closing
                await server.closed.wait()
            if cancel:
                with pytest.raises(asyncio.CancelledError):
                    await waiting
            else:
                await waiting
            await w.close()

    async def test_close_during_retrieve(self) -> None:
        """Should raise the error of an earlier write from a close that runs while a
        write retrieves a channel, and refuse that write."""
        unary = _HeldUnaryClient()
        async with _serve_writer(unary=unary) as (client, server):
            w = await client.open_async_writer(channels=1)
            await w.write(1, [-1.0])
            retrieving = asyncio.create_task(w.write("slow", 1.0))
            assert await asyncio.to_thread(unary.started.wait, 5)
            with pytest.raises(Exception, match="negative sample"):
                await w.close()
            unary.release.set()
            with pytest.raises(Exception, match="negative sample"):
                await retrieving
        assert server.written == [-1]

    @pytest.mark.parametrize("waiting_call", [False, True])
    async def test_canceled_close_of_hung_core(self, *, waiting_call: bool) -> None:
        """Should drop the connection at once when a close is canceled and the Core
        answers nothing, the closing handshake included."""
        async with _serve_hung(answer_open=True) as client:
            w = await client.open_async_writer(channels=1)
            waiting = asyncio.create_task(w.commit()) if waiting_call else None
            await asyncio.sleep(0.05)
            async with asyncio.timeout(2):
                with pytest.raises(TimeoutError):
                    async with asyncio.timeout(0.1):
                        await w.close()
                if waiting is not None:
                    with pytest.raises(sy.WriterClosed):
                        await waiting
                await w.close()

    async def test_canceled_open_of_hung_core(self) -> None:
        """Should drop the connection at once when an open is canceled and the Core
        answers nothing, the closing handshake included."""
        async with _serve_hung(answer_open=False) as client:
            # The channel retrieve takes a second.
            async with asyncio.timeout(4):
                with pytest.raises(TimeoutError):
                    async with asyncio.timeout(1.5):
                        await client.open_async_writer(channels=1)

    async def test_canceled_close(self) -> None:
        """Should free the connection, and fail the waiting call, when the close is
        canceled."""
        async with _serve_writer(delay=1) as (client, server):
            w = await client.open_async_writer(channels=1)
            waiting = asyncio.create_task(w.commit())
            await asyncio.sleep(0.05)
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(0.1):
                    await w.close()
            async with asyncio.timeout(5):
                with pytest.raises(sy.WriterClosed):
                    await waiting
                await server.closed.wait()
            await w.close()


class _End:
    """Whether a spec ended the writer stream, as the Core would."""

    ended = False
    send_closed = False


class _EndableStream[RQ: BaseModel, RS: BaseModel]:
    """A writer stream that a spec can end as the Core would."""

    def __init__(self, res_t: type[RS], end: _End) -> None:
        self._res_t = res_t
        self._end = end

    def send(self, request: RQ) -> None: ...

    def receive(self, *, timeout: float | None = None) -> RS:
        if self._end.ended or self._end.send_closed:
            raise EOF()
        return self._res_t(
            command=WriterCommand.OPEN,
            end=sy.Timestamp(0),
            err=ExceptionPayload(type=None, data=None),
            authorized=True,
        )

    def received(self) -> bool:
        return False

    def close_send(self) -> None:
        self._end.send_closed = True

    def close(self) -> None:
        pass


class _EndableTransport:
    """A stream transport whose writer stream a spec can end."""

    def __init__(self) -> None:
        self.end = _End()

    def use(self, *middleware: Middleware) -> None: ...

    def with_codec(self, codec: Codec) -> "_EndableTransport":
        return self

    def stream[RQ: BaseModel, RS: BaseModel](
        self, target: str, req_t: type[RQ], res_t: type[RS]
    ) -> Stream[RQ, RS]:
        return _EndableStream[RQ, RS](res_t, self.end)


def _open_endable(transport: _EndableTransport) -> Writer:
    return Writer(
        start=None,
        client=transport,
        registry=create_registry(),
        adapter=WriteFrameAdapter(retriever=Retriever(client=MockUnaryClient())),
    )
