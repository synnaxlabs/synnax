#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
from collections.abc import AsyncGenerator, Callable, Iterator
from contextlib import asynccontextmanager
from datetime import UTC, datetime, timedelta
from typing import Any, override

import numpy as np
import pydantic
import pytest

import synnax as sy
from freighter import StreamClosed
from synnax.framer.iterator import AsyncIterator
from tests.channel import create_stored
from tests.fake_core import FakeCore, connect, end_open
from tests.framer import SlowUnaryClient
from x.strings import random_name
from x.telem import CrudeSeries, seconds_linspace


def _write(ch: sy.Channel, values: CrudeSeries, *, first: int = 1) -> None:
    """Writes values to ch, one second apart, from second first."""
    stamps = seconds_linspace(first, count=len(np.asarray(values)))
    ch.write(stamps[0], values, time=stamps)


def _write_ten(ch: sy.Channel) -> None:
    """Writes the values 1 to 10 to ch at seconds 1 to 10."""
    _write(ch, np.arange(1, 11))


@pytest.mark.framer
@pytest.mark.iterator
class TestIterator:
    def test_basic_iterate(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        data_ch = stored_channel
        d = np.arange(50.0)
        _write(data_ch, d)
        with client.open_iterator(sy.TimeRange.MAX, data_ch.key) as i:
            frames = [f[data_ch.key].to_numpy() for f in i]
        assert np.array_equal(np.concatenate(frames), d)

    def test_valid(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should be valid after a read and invalid after a seek."""
        _write(stored_channel, np.arange(5.0))
        with client.open_iterator(sy.TimeRange.MAX, stored_channel.key) as i:
            assert i.seek_first()
            assert not i.valid()
            assert i.next(sy.framer.AUTO_SPAN)
            assert i.valid()

    def test_auto_chunk(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        data_ch = stored_channel
        _write_ten(data_ch)
        with client.open_iterator(sy.TimeRange.MAX, data_ch.key, chunk_size=4) as i:
            assert i.seek_first()
            for start, count in ((1, 4), (5, 4), (9, 2)):
                assert i.next(sy.framer.AUTO_SPAN)
                values = i.value[data_ch.key].to_numpy().tolist()
                assert values == list(range(start, start + count))
                times = i.value.time(data_ch.key)
                assert list(times) == list(seconds_linspace(start, count=count))
            assert not i.next(sy.framer.AUTO_SPAN)

    def test_auto_chunk_reverse(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        data_ch = stored_channel
        _write_ten(data_ch)
        with client.open_iterator(sy.TimeRange.MAX, data_ch.key, chunk_size=4) as i:
            assert i.seek_last()
            for start, count in ((7, 4), (3, 4), (1, 2)):
                assert i.prev(sy.framer.AUTO_SPAN)
                values = i.value[data_ch.key].to_numpy().tolist()
                assert values == list(range(start, start + count))
            assert not i.prev(sy.framer.AUTO_SPAN)

    def test_time_of_a_read(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should give the time of a channel that the iterator reads."""
        data_ch = stored_channel
        stamps = seconds_linspace(1, count=3)
        _write(data_ch, np.arange(3.0))
        with client.open_iterator(sy.TimeRange.MAX, data_ch.key) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            assert list(i.value.time(data_ch.key)) == list(stamps)

    def test_advanced_iterate(
        self, client: sy.Synnax, stored_channel: sy.Channel
    ) -> None:
        data_ch = stored_channel
        for block in ([0, 1, 2, 3, 4, 5], [10, 11, 12, 13], [15, 16, 17, 18, 19]):
            seconds = np.array(block).astype(np.int64)
            client.write(
                sy.Timestamp(block[0] * sy.TimeSpan.SECOND),
                {"time": seconds * int(sy.TimeSpan.SECOND), data_ch.key: seconds},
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
        stored_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should keep every factor-th sample and report the factor as the multiple,
        and keep every sample under a factor of 0 or 1"""
        data_ch = stored_channel
        _write(data_ch, np.arange(1, 9, dtype=np.float32))
        with client.open_iterator(
            sy.TimeRange.MAX,
            data_ch.key,
            reduction=sy.StrideReduction(factor=factor),
        ) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            series = i.value[data_ch.key]
            assert np.array_equal(series.to_numpy(), np.array(expected))
            assert series.series[0].alignment_multiple == max(factor, 1)

    def test_stride_multiple_domains(self, client: sy.Synnax) -> None:
        """Should keep every factor-th sample of each domain"""
        data_ch = create_stored(client, sy.DataType.FLOAT32)

        # First domain
        _write(data_ch, [1.0, 2.0, 3.0])

        # Second domain (gap)
        _write(data_ch, [10.0, 11.0, 12.0, 13.0], first=10)

        with client.open_iterator(
            sy.TimeRange.MAX,
            data_ch.key,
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
        stored_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should reduce each channel under the point limit with the aggregation."""
        data_ch = stored_channel
        _write(data_ch, [4.0, 1.0, 3.0, 8.0, 5.0, 2.0, 6.0, 7.0])
        with client.open_iterator(
            sy.TimeRange.MAX,
            data_ch.key,
            reduction=sy.LimitReduction(
                aggregation=aggregation, point_limit=point_limit
            ),
        ) as i:
            assert i.seek_first()
            assert i.next(sy.framer.AUTO_SPAN)
            data = i.value[data_ch.key].series[0]
            time = i.value.time(data_ch.key).series[0]
            assert np.array_equal(data.to_numpy(), np.array(expected))
            assert data.alignment_multiple == multiple
            assert data.alignment == time.alignment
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
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should read every chunk in order, and start over in a second loop."""
        data_ch = stored_channel
        _write_ten(data_ch)
        async with await client.open_async_iterator(
            sy.TimeRange.MAX, data_ch.name, chunk_size=4
        ) as i:
            for _ in range(2):
                chunks = [f[data_ch.name].to_numpy().tolist() async for f in i]
                assert chunks == [[1, 2, 3, 4], [5, 6, 7, 8], [9, 10]]

    @pytest.mark.asyncio
    async def test_valid(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should be valid after a read and invalid after a seek."""
        _write_ten(stored_channel)
        async with await client.open_async_iterator(
            sy.TimeRange.MAX, stored_channel.key
        ) as i:
            assert await i.seek_first()
            assert not await i.valid()
            assert await i.next(sy.framer.AUTO_SPAN)
            assert await i.valid()

    @pytest.mark.asyncio
    async def test_seek(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should read forward and backward from each seek."""
        data_ch = stored_channel
        _write_ten(data_ch)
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
    async def test_reduction(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should send the reduction to the Core."""
        data_ch = stored_channel
        _write_ten(data_ch)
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


class _IteratorCore(FakeCore):
    """Answers an iterator over channel 1 with three chunks, each after delay seconds.
    With answers_open False, the open gets no answer."""

    def __init__(self, delay: float = 0, *, answers_open: bool = True) -> None:
        super().__init__()
        self._delay = delay
        self._answers_open = answers_open
        self._chunks: Iterator[list[float]] = iter([])

    @override
    def end(self) -> dict[str, Any]:
        return self._ack(0, ok=False)

    @override
    async def answer(self, request: dict[str, Any]) -> None:
        ack = True
        match request["command"]:
            case 0 if not self._answers_open:
                return
            case 1:
                await asyncio.sleep(self._delay)
                chunk = next(self._chunks, None)
                ack = chunk is not None
                if chunk is not None:
                    await self.send_frame(sy.Frame({1: sy.Series(chunk)}))
            case 3:
                self._chunks = iter([[1.0, 2.0], [3.0, 4.0], [5.0]])
        await self.send(self._ack(request["command"], ok=ack))

    @staticmethod
    def _ack(command: int, *, ok: bool) -> dict[str, Any]:
        return {
            "variant": 1,
            "command": command,
            "ack": ok,
            "error": None,
            "frame": {"keys": [], "series": []},
        }


@asynccontextmanager
async def _open(
    delay: float = 0,
) -> AsyncGenerator[tuple[AsyncIterator, _IteratorCore]]:
    """Opens an async iterator over channel 1, at its first chunk. A chunk takes delay
    seconds."""
    core = _IteratorCore(delay)
    async with connect(core) as client:
        i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
        await i.seek_first()
        yield i, core


@pytest.mark.framer
@pytest.mark.iterator
@pytest.mark.asyncio
class TestAsyncIteratorLoop:
    """Specs that need no Core."""

    async def test_slow_channel_retrieve(self) -> None:
        """Should keep the event loop running while the channel retrieve waits."""
        unary = SlowUnaryClient()
        async with connect(_IteratorCore(), unary) as client:
            i = await client.open_async_iterator(sy.TimeRange.MAX, 1)
            await i.close()
        assert unary.answers == [True]

    async def test_iterate(self) -> None:
        """Should read every chunk, start over in a second loop, and resume with
        anext. The Core shares the loop, so it cannot answer a call that blocks."""
        chunks = [[1, 2], [3, 4], [5]]
        async with _open(delay=0.05) as (i, _), i:
            for _ in range(2):
                assert [f[1].to_numpy().tolist() async for f in i] == chunks
            with pytest.raises(StopAsyncIteration):
                await anext(i)
            await i.seek_first()
            assert (await anext(i))[1].to_numpy().tolist() == chunks[0]

    async def test_canceled_call(self) -> None:
        """Should refuse each call after a canceled one, and still close."""
        async with _open(delay=0.5) as (i, core):
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(0.05):
                    await i.next(sy.framer.AUTO_SPAN)
            for _ in range(2):
                with pytest.raises(RuntimeError, match="has not finished"):
                    await i.seek_first()
            async with asyncio.timeout(5):
                await i.close()
                await core.closed.wait()

    async def test_concurrent_call(self) -> None:
        """Should refuse a call while another one runs, and finish the first."""
        async with _open(delay=0.2) as (i, _), i:
            first = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            with pytest.raises(RuntimeError, match="has not finished"):
                await i.next(sy.framer.AUTO_SPAN)
            assert await first
            assert i.value[1].to_numpy().tolist() == [1, 2]
            assert await i.next(sy.framer.AUTO_SPAN)

    @pytest.mark.parametrize("hangs", [False, True])
    async def test_canceled_open(self, hangs: bool) -> None:
        """Should close the connection when the open is canceled, and not wait for a
        Core that hangs."""
        core = _IteratorCore(answers_open=False)
        async with connect(core) as client:
            opening = asyncio.create_task(
                client.open_async_iterator(sy.TimeRange.MAX, 1)
            )
            await end_open(core, opening, hangs=hangs)
            assert opening.cancelled()

    async def test_failed_open(self) -> None:
        """Should free the connection at once when the answer to the open is not valid
        and the Core then hangs."""
        core = _IteratorCore(answers_open=False)
        async with connect(core) as client:
            opening = asyncio.create_task(
                client.open_async_iterator(sy.TimeRange.MAX, 1)
            )
            await end_open(core, opening, invalid=True)
            assert isinstance(opening.exception(), pydantic.ValidationError)

    @pytest.mark.parametrize("is_async", [False, True])
    async def test_crude_times(self, is_async: bool) -> None:
        """Should send a crude time range, crude spans, and crude timestamps as
        nanoseconds."""
        core = _IteratorCore()
        async with connect(core) as client:
            if is_async:
                a = await client.open_async_iterator((1, "1970-01-01T00:00:01Z"), 1)
                await a.next(timedelta(seconds=1))
                await a.prev(5)
                await a.seek_le(datetime.fromtimestamp(2, UTC))
                await a.seek_ge(np.datetime64(3, "s"))
                await a.close()
            else:

                def run() -> None:
                    bounds = {"start": 1, "end": sy.TimeSpan.SECOND}
                    with client.open_iterator(bounds, 1) as i:
                        i.next(timedelta(seconds=1))
                        i.prev(5)
                        i.seek_le(datetime.fromtimestamp(2, UTC))
                        i.seek_ge(np.datetime64(3, "s"))

                # The Core shares the loop, so a call that blocks runs off it.
                await asyncio.to_thread(run)
        first, following, previous, before, after = core.requests
        assert first["bounds"] == {"start": 1, "end": 10**9}
        assert following["span"] == 10**9
        assert previous["span"] == 5
        assert before["stamp"] == 2 * 10**9
        assert after["stamp"] == 3 * 10**9

    async def test_close_during_loop(self) -> None:
        """Should let the waiting read finish, then fail the loop and close."""
        async with _open(delay=0.2) as (i, core):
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
                await core.closed.wait()
            assert count == 2
            with pytest.raises(StreamClosed):
                await i.seek_first()
            await i.close()

    async def test_close_after_reader_cancel(self) -> None:
        """Should close while a canceled reader has not stopped yet."""
        async with _open(delay=0.2) as (i, core):
            reader = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            reader.cancel()
            async with asyncio.timeout(5):
                await i.close()
                await core.closed.wait()
            with pytest.raises(asyncio.CancelledError):
                await reader

    async def test_canceled_close(self) -> None:
        """Should close the connection, and fail the waiting read, when the close is
        canceled."""
        async with _open(delay=1) as (i, core):
            reader = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            with pytest.raises(TimeoutError):
                async with asyncio.timeout(0.1):
                    await i.close()
            async with asyncio.timeout(5):
                with pytest.raises(StreamClosed):
                    await reader
                await core.closed.wait()

    async def test_canceled_close_stalled_core(self) -> None:
        """Should not wait for a Core that hangs when the close is canceled."""
        async with _open(delay=0.2) as (i, core):
            reader = asyncio.create_task(i.next(sy.framer.AUTO_SPAN))
            await asyncio.sleep(0.05)
            core.stall()
            closes = [asyncio.create_task(i.close()) for _ in range(2)]
            await asyncio.sleep(0.05)
            closes[0].cancel()
            # Less than the time that the closing handshake waits for the Core.
            _, waiting = await asyncio.wait([*closes, reader], timeout=5)
            core.resume()
            assert not waiting
            assert closes[0].cancelled()
            assert closes[1].exception() is None
            assert isinstance(reader.exception(), StreamClosed)
            async with asyncio.timeout(5):
                await core.closed.wait()
