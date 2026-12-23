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
from collections.abc import AsyncGenerator, Callable, Iterator
from contextlib import asynccontextmanager, suppress

import numpy as np
import pydantic
import pytest
from websockets.asyncio.server import ServerConnection, serve
from websockets.exceptions import ConnectionClosed

import synnax as sy
from freighter import URL, AsyncWebsocketClient, StreamClosed, WebsocketClient
from synnax.framer.codec import (
    HIGH_PERF_SPECIAL_CHAR,
    LOW_PERF_SPECIAL_CHAR,
    Codec,
)
from tests.framer import SlowUnaryClient, framer_client
from x.codec import JSONCodec
from x.exceptions import Registry
from x.strings import random_name
from x.telem import seconds_linspace


def _write_ten(idx_ch: sy.Channel, data_ch: sy.Channel) -> None:
    """Writes the values 1 to 10 to data_ch at seconds 1 to 10."""
    idx_ch.write(sy.TimeSpan.SECOND * 1, seconds_linspace(1, count=10))
    data_ch.write(sy.TimeSpan.SECOND * 1, np.arange(1, 11))


@pytest.mark.framer
@pytest.mark.iterator
class TestIterator:
    def test_basic_iterate(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        idx_ch, _ = indexed_pair
        d = seconds_linspace(1, count=50)
        idx_ch.write(sy.TimeSpan.SECOND * 1, d)
        with client.open_iterator(sy.TimeRange.MAX, idx_ch.key) as i:
            for f in i:
                assert np.array_equal(f[idx_ch.key], d)

    def test_valid(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should be valid after a read and invalid after a seek."""
        idx_ch, _ = indexed_pair
        idx_ch.write(sy.TimeSpan.SECOND * 1, seconds_linspace(1, count=5))
        with client.open_iterator(sy.TimeRange.MAX, idx_ch.key) as i:
            assert i.seek_first()
            assert not i.valid()
            assert i.next(sy.framer.AUTO_SPAN)
            assert i.valid()

    def test_auto_chunk(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        d = seconds_linspace(1, count=10)
        idx_ch, _ = indexed_pair
        idx_ch.write(sy.TimeSpan.SECOND * 1, d)
        with client.open_iterator(sy.TimeRange.MAX, idx_ch.key, chunk_size=4) as i:
            assert i.seek_first()
            for start, count in ((1, 4), (5, 4), (9, 2)):
                i.next(sy.framer.AUTO_SPAN)
                values = i.value[idx_ch.key].to_numpy().tolist()
                assert np.array_equal(values, seconds_linspace(start, count=count))
            assert not i.next(sy.framer.AUTO_SPAN)

    def test_auto_chunk_reverse(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        d = seconds_linspace(1, count=10)
        idx_ch, _ = indexed_pair
        idx_ch.write(sy.TimeSpan.SECOND * 1, d)
        with client.open_iterator(sy.TimeRange.MAX, idx_ch.key, chunk_size=4) as i:
            assert i.seek_last()
            for start, count in ((7, 4), (3, 4), (1, 2)):
                assert i.prev(sy.framer.AUTO_SPAN)
                values = i.value[idx_ch.key].to_numpy().tolist()
                assert np.array_equal(values, seconds_linspace(start, count=count))
            assert not i.prev(sy.framer.AUTO_SPAN)

    def test_time_of_a_read(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should give the time of a channel that the iterator reads."""
        idx_ch, data_ch = indexed_pair
        stamps = seconds_linspace(1, count=3)
        with client.open_writer(start=sy.TimeSpan.SECOND, channels=indexed_pair) as w:
            w.write({idx_ch.key: stamps, data_ch.key: np.arange(3.0)})
            w.commit()
        with client.open_iterator(sy.TimeRange.MAX, data_ch.key) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            assert list(i.value.time(data_ch.key)) == list(stamps)

    def test_advanced_iterate(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        idx_ch, data_ch = indexed_pair
        for block in ([0, 1, 2, 3, 4, 5], [10, 11, 12, 13], [15, 16, 17, 18, 19]):
            seconds = np.array(block).astype(np.int64)
            client.write(
                sy.Timestamp(block[0] * sy.TimeSpan.SECOND),
                {idx_ch.key: seconds * int(sy.TimeSpan.SECOND), data_ch.key: seconds},
            )
        with client.open_iterator(sy.TimeRange.MAX, data_ch.key) as i:
            assert i.seek_ge(sy.Timestamp(16 * sy.TimeSpan.SECOND))
            assert i.next(4 * sy.TimeSpan.SECOND)
            values = i.value[data_ch.key].to_numpy().tolist()
            assert values == [16, 17, 18, 19]

            assert i.seek_last()
            assert i.prev(4 * sy.TimeSpan.SECOND)
            values = i.value[data_ch.key].to_numpy().tolist()
            assert values == [16, 17, 18, 19]

            assert i.prev(11 * sy.TimeSpan.SECOND)
            values = i.value[data_ch.key].to_numpy().tolist()
            assert values == [5, 10, 11, 12, 13, 15]

            assert i.seek_le(sy.Timestamp(6 * sy.TimeSpan.SECOND))
            assert i.prev(3 * sy.TimeSpan.SECOND)
            values = i.value[data_ch.key].to_numpy().tolist()
            assert values == [3, 4, 5]

            assert not i.seek_le(sy.Timestamp(-1))
            assert not i.seek_ge(sy.Timestamp(20 * sy.TimeSpan.SECOND))

    def test_seek_keyframe_not_video(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """Should fail to seek a keyframe in a channel that is not video."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        iterator = client.open_iterator(sy.TimeRange.MAX, data_ch.key)
        assert not iterator.seek_keyframe(sy.Timestamp(sy.TimeSpan.SECOND))
        with pytest.raises(sy.ValidationError, match="seek a keyframe"):
            iterator.close()

    def def_test_calculated_channel(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        idx_ch, data_ch = indexed_pair
        idx_ch.write(0, np.array([0, 1, 2, 3, 4, 5]).astype(np.int64))
        data_ch.write(0, np.array([0, 1, 2, 3, 4, 5]).astype(np.int64))
        calc = client.channels.retrieve(
            client.calculations.create(
                name="calc", expression=f"return 2 * {data_ch.name}"
            ).output
        )
        data = calc.read(sy.TimeRange.MAX)
        assert np.array_equal(data, np.array([0, 2, 4, 6, 8, 10]))

    def test_read_latest(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        latest = client.read_latest(data_ch.key, n=3)
        assert np.array_equal(latest, np.array([8, 9, 10]))

    def test_read_latest_single_name(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a MultiSeries for a single name"""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        latest = client.read_latest(data_ch.name, n=3)
        assert isinstance(latest, sy.MultiSeries)
        assert np.array_equal(latest, np.array([8, 9, 10]))

    def test_read_latest_one_key_list(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a Frame for a list with one key"""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        frame = client.read_latest([data_ch.key], n=3)
        assert isinstance(frame, sy.Frame)
        assert frame.channels == [data_ch.key]
        assert np.array_equal(frame[data_ch.key], np.array([8, 9, 10]))

    def test_read_latest_one_name_list(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a Frame for a list with one name"""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        frame = client.read_latest([data_ch.name], n=3)
        assert isinstance(frame, sy.Frame)
        assert np.array_equal(frame[data_ch.name], np.array([8, 9, 10]))

    def test_read_latest_keys_and_names(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a Frame for a list that mixes keys and names"""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        frame = client.read_latest([idx_ch.key, data_ch.name], n=3)
        assert isinstance(frame, sy.Frame)
        assert frame.channels == [idx_ch.key, data_ch.name]
        assert np.array_equal(frame[data_ch.name], np.array([8, 9, 10]))

    def test_read_latest_frame(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        frame = client.read_latest([idx_ch.key, data_ch.key], n=3)
        assert np.array_equal(frame[data_ch.key], np.array([8, 9, 10]))
        assert np.array_equal(
            frame[idx_ch.key],
            np.array(
                [
                    8 * sy.TimeSpan.SECOND,
                    9 * sy.TimeSpan.SECOND,
                    10 * sy.TimeSpan.SECOND,
                ]
            ),
        )

    def test_read_latest_empty_channel(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Test reading latest from an empty channel."""
        _idx_ch, data_ch = indexed_pair
        # Don't write any data
        result = client.read_latest(data_ch.key, n=5)
        assert len(result) == 0

    def test_read_latest_empty_channel_frame(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Test reading latest frame from empty channels."""
        idx_ch, data_ch = indexed_pair
        # Don't write any data
        frame = client.read_latest([idx_ch.key, data_ch.key], n=5)
        assert len(frame[data_ch.key]) == 0
        assert len(frame[idx_ch.key]) == 0

    def test_read_latest_single_sample(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Test reading latest when channel has only one sample."""
        idx_ch, data_ch = indexed_pair
        idx_ch.write(sy.TimeSpan.SECOND * 1, seconds_linspace(1, count=1))
        data_ch.write(sy.TimeSpan.SECOND * 1, [42.0])

        # Request more samples than available
        result = client.read_latest(data_ch.key, n=5)
        assert np.array_equal(result, np.array([42.0]))

        # Request exactly one sample
        result = client.read_latest(data_ch.key, n=1)
        assert np.array_equal(result, np.array([42.0]))

    def test_read_latest_n_zero(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Test reading latest with n=0."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)

        # n=0 should return empty result
        result = client.read_latest(data_ch.key, n=0)
        assert len(result) == 0

    def test_read_latest_n_negative(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Test reading latest with negative n (should handle gracefully)."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)

        # Negative n might be treated as 0 or raise an error
        try:
            result = client.read_latest(data_ch.key, n=-5)
            # If it doesn't raise, it should return empty or behave like n=0
            assert len(result) == 0
        except ValueError:
            # This is also acceptable behavior
            pass

    def test_read_latest_very_large_n(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Test reading latest with n much larger than available data."""
        idx_ch, data_ch = indexed_pair
        time_data = seconds_linspace(1, count=5)
        data = np.arange(1, 6)
        idx_ch.write(sy.TimeSpan.SECOND * 1, time_data)
        data_ch.write(sy.TimeSpan.SECOND * 1, data)

        # Request 1 million samples when only 5 exist
        result = client.read_latest(data_ch.key, n=1_000_000)
        assert np.array_equal(result, np.array([1, 2, 3, 4, 5]))

    def test_read_latest_multiple_channels_different_lengths(
        self, client: sy.Synnax
    ) -> None:
        """Test reading latest from multiple channels with different data lengths."""
        # Create channels with shared index
        idx_ch = client.channels.create(
            name=random_name(),
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )

        data_ch1 = client.channels.create(
            name=random_name(),
            data_type=sy.DataType.FLOAT32,
            index=idx_ch.key,
        )

        data_ch2 = client.channels.create(
            name=random_name(),
            data_type=sy.DataType.FLOAT32,
            index=idx_ch.key,
        )

        # Write different amounts of data to each channel
        time_data_long = seconds_linspace(1, count=20)

        # Write 20 samples to channel 1
        idx_ch.write(sy.TimeSpan.SECOND * 1, time_data_long)
        data_ch1.write(sy.TimeSpan.SECOND * 1, np.arange(1, 21))

        # Write only 5 samples to channel 2 (at the beginning of the time range)
        data_ch2.write(sy.TimeSpan.SECOND * 1, np.arange(100, 105))

        # Request latest 10 samples
        frame = client.read_latest([data_ch1.key, data_ch2.key], n=10)

        # Channel 1 should have the last 10 samples
        assert np.array_equal(frame[data_ch1.key], np.arange(11, 21))

        # Channel 2 should have only 5 samples (all it has)
        assert len(frame[data_ch2.key]) == 5
        assert np.array_equal(frame[data_ch2.key], np.arange(100, 105))

    def test_read_latest_sparse_data(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Test reading latest with gaps in the data."""
        idx_ch, data_ch = indexed_pair

        # Write data with gaps
        # First chunk: samples at t=1,2,3
        idx_ch.write(
            sy.TimeSpan.SECOND * 1,
            seconds_linspace(1, count=3),
        )
        data_ch.write(sy.TimeSpan.SECOND * 1, [1.0, 2.0, 3.0])

        # Second chunk: samples at t=10,11,12 (gap from 3 to 10)
        idx_ch.write(
            sy.TimeSpan.SECOND * 10,
            seconds_linspace(10, count=3),
        )
        data_ch.write(sy.TimeSpan.SECOND * 10, [10.0, 11.0, 12.0])

        # Read latest 4 samples - should get the last 4 available
        result = client.read_latest(data_ch.key, n=4)
        # Should get [3.0, 10.0, 11.0, 12.0] or just [10.0, 11.0, 12.0] depending on
        # implementation
        assert len(result) >= 3  # At minimum should get the last chunk
        assert 12.0 in result  # Should definitely include the latest value

    def test_read_latest_default_n(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Test reading latest with default n=1."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)

        # Call without specifying n (should default to 1)
        result = client.read_latest(data_ch.key)
        assert np.array_equal(result, np.array([10]))

    @pytest.mark.parametrize(
        ("factor", "expected"),
        [
            (0, [1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0]),
            (1, [1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0]),
            (2, [1.0, 3.0, 5.0, 7.0]),
            (3, [1.0, 4.0, 7.0]),
        ],
    )
    def test_stride_factor(
        self,
        factor: int,
        expected: list[float],
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should keep every factor-th sample and report the factor as the multiple,
        and keep every sample under a factor of 0 or 1"""
        idx_ch, data_ch = indexed_pair
        idx_ch.write(sy.TimeSpan.SECOND * 1, seconds_linspace(1, count=8))
        data_ch.write(
            sy.TimeSpan.SECOND * 1,
            np.array([1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0], dtype=np.float32),
        )
        with client.open_iterator(
            sy.TimeRange.MAX,
            [idx_ch.key, data_ch.key],
            reduction=sy.StrideReduction(factor=factor),
        ) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            series = i.value[data_ch.key]
            assert np.array_equal(series.to_numpy(), np.array(expected))
            assert series.series[0].alignment_multiple == max(factor, 1)

    def test_stride_multiple_domains(self, client: sy.Synnax) -> None:
        """Should keep every factor-th sample of each domain"""
        idx_ch = client.channels.create(
            name=random_name(),
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        data_ch = client.channels.create(
            name=random_name(),
            data_type=sy.DataType.FLOAT32,
            index=idx_ch.key,
        )

        # First domain
        idx_ch.write(sy.TimeSpan.SECOND * 1, seconds_linspace(1, count=3))
        data_ch.write(
            sy.TimeSpan.SECOND * 1, np.array([1.0, 2.0, 3.0], dtype=np.float32)
        )

        # Second domain (gap)
        idx_ch.write(sy.TimeSpan.SECOND * 10, seconds_linspace(10, count=4))
        data_ch.write(
            sy.TimeSpan.SECOND * 10,
            np.array([10.0, 11.0, 12.0, 13.0], dtype=np.float32),
        )

        with client.open_iterator(
            sy.TimeRange.MAX,
            [idx_ch.key, data_ch.key],
            reduction=sy.StrideReduction(factor=2),
        ) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            result = i.value[data_ch.key].to_numpy()
            assert np.array_equal(result, np.array([1.0, 3.0, 10.0, 12.0]))

    @pytest.mark.parametrize(
        ("aggregation", "point_limit", "expected", "multiple"),
        [
            ("min_max", 4, [1.0, 8.0, 2.0, 7.0], 2),
            ("average", 4, [2.5, 5.5, 3.5, 6.5], 2),
            ("decimate", 2, [4.0, 5.0], 4),
            ("min_max", 8, [4.0, 1.0, 3.0, 8.0, 5.0, 2.0, 6.0, 7.0], 1),
        ],
    )
    def test_aggregation(
        self,
        aggregation: sy.Aggregation,
        point_limit: int,
        expected: list[float],
        multiple: int,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        """Should reduce each channel under the point limit with the aggregation."""
        idx_ch, data_ch = indexed_pair
        idx_ch.write(sy.TimeSpan.SECOND * 1, seconds_linspace(1, count=8))
        data_ch.write(
            sy.TimeSpan.SECOND * 1,
            np.array([4.0, 1.0, 3.0, 8.0, 5.0, 2.0, 6.0, 7.0], dtype=np.float32),
        )
        with client.open_iterator(
            sy.TimeRange.MAX,
            [idx_ch.key, data_ch.key],
            reduction=sy.LimitReduction(
                aggregation=aggregation, point_limit=point_limit
            ),
        ) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            data = i.value[data_ch.key].series[0]
            index = i.value[idx_ch.key].series[0]
            assert np.array_equal(data.to_numpy(), np.array(expected))
            assert data.alignment_multiple == multiple
            assert data.alignment == index.alignment
            assert not i.next(sy.framer.AUTO_SPAN)

    @pytest.mark.parametrize(
        ("make", "field"),
        [
            (lambda: sy.StrideReduction(factor=-1), "factor"),
            (lambda: sy.LimitReduction(point_limit=0), "point_limit"),
            (lambda: sy.LimitReduction(point_limit=-1), "point_limit"),
            (lambda: sy.LimitReduction(point_limit=2**32), "point_limit"),
        ],
        ids=["negative_factor", "zero_limit", "negative_limit", "limit_overflow"],
    )
    def test_reduction_out_of_range(
        self, make: Callable[[], sy.Reduction], field: str
    ) -> None:
        """Should reject a reduction the unsigned wire fields would reinterpret."""
        with pytest.raises(pydantic.ValidationError, match=field):
            make()


@pytest.mark.framer
@pytest.mark.iterator
class TestAsyncIterator:
    @pytest.mark.asyncio
    async def test_basic_iterate(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should read every chunk in order, and start over in a second loop."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        async with await client.open_async_iterator(
            sy.TimeRange.MAX, [idx_ch.key, data_ch.name], chunk_size=4
        ) as i:
            for _ in range(2):
                chunks = [f[data_ch.name].to_numpy().tolist() async for f in i]
                assert chunks == [[1, 2, 3, 4], [5, 6, 7, 8], [9, 10]]

    @pytest.mark.asyncio
    async def test_valid(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should be valid after a read and invalid after a seek."""
        _write_ten(*indexed_pair)
        async with await client.open_async_iterator(
            sy.TimeRange.MAX, indexed_pair[0].key
        ) as i:
            assert await i.seek_first()
            assert not await i.valid()
            assert await i.next(sy.framer.AUTO_SPAN)
            assert await i.valid()

    @pytest.mark.asyncio
    async def test_seek(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should read forward and backward from each seek."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        async with await client.open_async_iterator(sy.TimeRange.MAX, data_ch.key) as i:
            assert await i.seek_ge(sy.Timestamp(8 * sy.TimeSpan.SECOND))
            assert await i.next(2 * sy.TimeSpan.SECOND)
            assert i.value[data_ch.key].to_numpy().tolist() == [8, 9]

            assert await i.seek_last()
            assert await i.prev(sy.framer.AUTO_SPAN)
            assert i.value[data_ch.key].to_numpy().tolist() == list(range(1, 11))

            assert await i.seek_le(sy.Timestamp(6 * sy.TimeSpan.SECOND))
            assert await i.prev(3 * sy.TimeSpan.SECOND)
            assert i.value[data_ch.key].to_numpy().tolist() == [3, 4, 5]

            assert not await i.seek_ge(sy.Timestamp(20 * sy.TimeSpan.SECOND))

    @pytest.mark.asyncio
    async def test_seek_keyframe_not_video(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should fail to seek a keyframe in a channel that is not video."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        iterator = await client.open_async_iterator(sy.TimeRange.MAX, data_ch.key)
        assert not await iterator.seek_keyframe(sy.Timestamp(sy.TimeSpan.SECOND))
        with pytest.raises(sy.ValidationError, match="seek a keyframe"):
            await iterator.close()

    @pytest.mark.asyncio
    async def test_reduction(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should send the reduction to the Core."""
        idx_ch, data_ch = indexed_pair
        _write_ten(idx_ch, data_ch)
        async with await client.open_async_iterator(
            sy.TimeRange.MAX, data_ch.key, reduction=sy.StrideReduction(factor=3)
        ) as i:
            values = [f[data_ch.key].to_numpy().tolist() async for f in i]
        assert values == [[1, 4, 7, 10]]

    @pytest.mark.asyncio
    async def test_channel_not_found(self, client: sy.Synnax) -> None:
        """Should fail to open on a channel that does not exist."""
        with pytest.raises(sy.NotFoundError):
            await client.open_async_iterator(sy.TimeRange.MAX, random_name())


def _ack(command: int, *, ok: bool) -> dict[str, object]:
    return {
        "variant": 1,
        "command": command,
        "ack": ok,
        "error": None,
        "frame": {"keys": [], "series": []},
    }


class _IteratorServer:
    """Answers an iterator over channel 1 as the Core does, with three chunks."""

    def __init__(self, delay: float, silent_open: bool) -> None:
        self._delay = delay
        self._silent_open = silent_open
        self._codec = Codec()
        self._codec.update(keys=[1], data_types=[sy.DataType.FLOAT64])
        self.opened = asyncio.Event()
        self.closed = asyncio.Event()
        self._running = asyncio.Event()
        self._running.set()
        self._ws: ServerConnection | None = None

    def stall(self) -> None:
        """Stops the server from reading and answering, as a Core that hangs does."""
        assert self._ws is not None
        self._running.clear()
        self._ws.transport.pause_reading()

    def resume(self) -> None:
        assert self._ws is not None
        self._ws.transport.resume_reading()
        self._running.set()

    async def handle(self, ws: ServerConnection) -> None:
        self._ws = ws
        # A client that drops the connection fails the next send.
        with suppress(ConnectionClosed):
            await self._answer(ws)
        await ws.wait_closed()
        self.closed.set()

    async def _answer(self, ws: ServerConnection) -> None:
        await self._send(ws, {"type": "open"})
        chunks: Iterator[list[float]] = iter([])
        async for msg in ws:
            req = json.loads(msg)
            if req["type"] == "close":
                await self._send(ws, {"type": "close", "payload": _ack(0, ok=False)})
                break
            command = req["payload"]["command"]
            if command == 0:
                self.opened.set()
            if command == 0 and self._silent_open:
                continue
            if command == 3:
                chunks = iter([[1.0, 2.0], [3.0, 4.0], [5.0]])
            ack = True
            if command == 1:
                await asyncio.sleep(self._delay)
                await self._running.wait()
                chunk = next(chunks, None)
                ack = chunk is not None
                if chunk is not None:
                    await self._send_frame(ws, chunk)
            await self._send(ws, {"type": "data", "payload": _ack(command, ok=ack)})

    async def _send(self, ws: ServerConnection, msg: dict[str, object]) -> None:
        await ws.send(bytes([LOW_PERF_SPECIAL_CHAR]) + json.dumps(msg).encode())

    async def _send_frame(self, ws: ServerConnection, values: list[float]) -> None:
        frame = sy.Frame([1], [sy.Series(values)]).to_payload()
        data = bytearray(self._codec.encode(frame, start_offset=1))
        data[0] = HIGH_PERF_SPECIAL_CHAR
        await ws.send(bytes(data))


@asynccontextmanager
async def _serve_iterator(
    *,
    delay: float = 0,
    silent_open: bool = False,
    unary: SlowUnaryClient | None = None,
) -> AsyncGenerator[tuple[sy.framer.Client, _IteratorServer]]:
    handler = _IteratorServer(delay, silent_open)
    async with serve(handler.handle, "127.0.0.1", 0) as server:
        url = URL(host="127.0.0.1", port=next(iter(server.sockets)).getsockname()[1])
        yield (
            framer_client(
                stream_client=WebsocketClient(
                    encoder=JSONCodec(), registry=Registry(), base_url=url
                ),
                async_client=AsyncWebsocketClient(
                    encoder=JSONCodec(), registry=Registry(), base_url=url
                ),
                unary=unary or SlowUnaryClient(),
            ),
            handler,
        )


@pytest.mark.framer
@pytest.mark.iterator
class TestAsyncIteratorLoop:
    """Specs that need no Core."""

    @pytest.mark.asyncio
    async def test_slow_channel_retrieve(self) -> None:
        """Should keep the event loop running while the channel retrieve waits."""
        unary = SlowUnaryClient()
        async with _serve_iterator(unary=unary) as (client, _):
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            await i.close()
        assert unary.answers == [True]

    @pytest.mark.asyncio
    async def test_slow_reply(self) -> None:
        """Should keep the event loop running while the Core reads a chunk. The server
        shares the loop, so it cannot answer a call that blocks."""
        async with (
            _serve_iterator(delay=0.5) as (client, _),
            await client.open_async_iterator(sy.TimeRange.MAX, 1) as i,
        ):
            await i.seek_first()
            assert await i.next(sy.framer.AUTO_SPAN)

    @pytest.mark.asyncio
    async def test_iterate(self) -> None:
        """Should read every chunk, start over in a second loop, and resume with
        anext."""
        chunks = [[1, 2], [3, 4], [5]]
        async with (
            _serve_iterator() as (client, _),
            await client.open_async_iterator(sy.TimeRange.MAX, 1) as i,
        ):
            for _ in range(2):
                assert [f[1].to_numpy().tolist() async for f in i] == chunks
            with pytest.raises(StopAsyncIteration):
                await anext(i)
            await i.seek_first()
            assert (await anext(i))[1].to_numpy().tolist() == chunks[0]

    @pytest.mark.asyncio
    async def test_canceled_call(self) -> None:
        """Should refuse each call after a canceled one, and still close."""
        async with _serve_iterator(delay=0.5) as (client, server):
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            await i.seek_first()
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(0.05):
                    await i.next(sy.framer.AUTO_SPAN)
            for _ in range(2):
                with pytest.raises(RuntimeError, match="has not finished"):
                    await i.seek_first()
            async with asyncio.timeout(5):
                await i.close()
                await server.closed.wait()

    @pytest.mark.asyncio
    async def test_concurrent_call(self) -> None:
        """Should refuse a call while another one runs, and finish the first."""
        async with (
            _serve_iterator(delay=0.2) as (client, _),
            await client.open_async_iterator(sy.TimeRange.MAX, 1) as i,
        ):
            await i.seek_first()
            first = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            with pytest.raises(RuntimeError, match="has not finished"):
                await i.next(sy.framer.AUTO_SPAN)
            assert await first
            assert i.value[1].to_numpy().tolist() == [1, 2]
            assert await i.next(sy.framer.AUTO_SPAN)

    @pytest.mark.asyncio
    async def test_canceled_open(self) -> None:
        """Should close the connection when the open is canceled."""
        async with _serve_iterator(silent_open=True) as (client, server):
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(2):
                    await client.open_async_iterator(sy.TimeRange.MAX, 1)
            async with asyncio.timeout(5):
                await server.closed.wait()

    @pytest.mark.asyncio
    async def test_close_during_loop(self) -> None:
        """Should let the waiting read finish, then fail the loop and close."""
        async with _serve_iterator(delay=0.2) as (client, server):
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            count = 0

            async def read() -> None:
                nonlocal count
                async for f in i:
                    count += len(f[1])

            reader = asyncio.create_task(read())
            await asyncio.sleep(0.1)
            async with asyncio.timeout(5):
                await i.close()
                with pytest.raises(StreamClosed):
                    await reader
                await server.closed.wait()
            assert count == 2
            with pytest.raises(StreamClosed):
                await i.seek_first()
            await i.close()

    @pytest.mark.asyncio
    async def test_close_after_reader_cancel(self) -> None:
        """Should close while a canceled reader has not stopped yet."""
        async with _serve_iterator(delay=0.2) as (client, server):
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            await i.seek_first()
            reader = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            reader.cancel()
            async with asyncio.timeout(5):
                await i.close()
                await server.closed.wait()
            with pytest.raises(asyncio.CancelledError):
                await reader

    @pytest.mark.asyncio
    async def test_canceled_close(self) -> None:
        """Should close the connection, and fail the waiting read, when the close is
        canceled."""
        async with _serve_iterator(delay=1) as (client, server):
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            await i.seek_first()
            reader = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(0.1):
                    await i.close()
            async with asyncio.timeout(5):
                with pytest.raises(StreamClosed):
                    await reader
                await server.closed.wait()

    @pytest.mark.asyncio
    async def test_canceled_close_stalled_core(self) -> None:
        """Should not wait for a Core that hangs when the close is canceled."""
        async with _serve_iterator(delay=0.2) as (client, server):
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            await i.seek_first()
            reader = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            server.stall()
            closes = [asyncio.create_task(i.close()) for _ in range(2)]
            await asyncio.sleep(0.05)
            closes[0].cancel()
            # Less than the time that the closing handshake waits for the Core.
            _, waiting = await asyncio.wait([*closes, reader], timeout=5)
            server.resume()
            assert not waiting
            assert closes[0].cancelled()
            assert closes[1].exception() is None
            assert isinstance(reader.exception(), StreamClosed)
            async with asyncio.timeout(5):
                await server.closed.wait()

    @pytest.mark.asyncio
    async def test_canceled_open_stalled_core(self) -> None:
        """Should not wait for a Core that hangs when the open is canceled."""
        async with _serve_iterator(silent_open=True) as (client, server):
            opening = asyncio.create_task(
                client.open_async_iterator(sy.TimeRange.MAX, 1)
            )
            async with asyncio.timeout(5):
                await server.opened.wait()
            server.stall()
            opening.cancel()
            # Less than the time that the closing handshake waits for the Core.
            _, waiting = await asyncio.wait([opening], timeout=5)
            server.resume()
            assert not waiting
            assert opening.cancelled()
            async with asyncio.timeout(5):
                await server.closed.wait()
