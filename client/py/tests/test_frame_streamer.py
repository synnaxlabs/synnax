#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import logging
import time
from collections.abc import AsyncGenerator, Sequence
from contextlib import asynccontextmanager
from typing import Any, override
from unittest.mock import Mock

import numpy as np
import pandas as pd
import pytest
from pydantic import ValidationError

import freighter
import synnax as sy
from freighter import EOF
from synnax.framer.streamer import AsyncStreamer
from tests.channel import assert_eventually_channels_are_found, create_stored
from tests.fake_core import FakeCore, connect, end_open
from tests.framer import ChannelUnaryClient, HeldUnaryClient, SlowUnaryClient
from x.strings import random_name

# Seconds to wait for a written sample to come back through the streamer.
READ_TIMEOUT = 5


def write(client: sy.Synnax, ch: sy.Channel, data: list[float]) -> None:
    with client.open_writer(sy.Timestamp.now(), ch.key) as w:
        w.write({ch.key: data})


SAMPLES = [1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0]


def assert_streams(
    s: sy.Streamer,
    w: sy.Writer,
    key: sy.channel.Key,
    data: Any,
    expected: Any = None,
) -> None:
    """Writes data and asserts the streamer reads expected, or data when expected is
    None."""
    w.write(pd.DataFrame({key: data}))
    frame = s.read(timeout=1)
    assert frame is not None
    assert np.array_equal(frame[key], data if expected is None else expected)


def read_while_writing(
    client: sy.Synnax, s: sy.Streamer, ch: sy.Channel
) -> sy.Frame | None:
    """Writes until the streamer reads a frame. The Core does not acknowledge an
    updated channel set, so a write can reach the relay before the update does."""
    with client.open_writer(sy.Timestamp.now(), ch.key) as w:
        deadline = time.monotonic() + READ_TIMEOUT
        while time.monotonic() < deadline:
            w.write({ch.key: [1.0]})
            if (frame := s.read(timeout=0.05)) is not None:
                return frame
    return None


@pytest.mark.framer
@pytest.mark.streamer
class TestStreamer:
    def test_basic_stream_virtual(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should correctly stream data for a virtual channel"""
        with client.open_streamer(virtual_channel.key) as s:
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
                for i in range(10):
                    data = np.random.rand(10).astype(np.float64)
                    w.write(pd.DataFrame({virtual_channel.key: data}))
                    frame = s.read(timeout=READ_TIMEOUT)
                    assert frame is not None, f"read {i} timed out"
                    assert np.array_equal(frame[virtual_channel.key], data)

    def test_stream_video(self, client: sy.Synnax) -> None:
        """Should stream each video frame with its bytes unchanged"""
        channel = client.channels.create(
            name=f"test_{random_name()}_video",
            data_type=sy.DataType.VIDEO,
            virtual=True,
        )
        # The second frame is larger than one network buffer.
        sent = [
            sy.VideoSample(
                data=b"\x00\x00\x00\x01\x67", codec=sy.VideoCodec.h264, keyframe=True
            ),
            sy.VideoSample(
                data=bytes(range(256)) * 1024, codec=sy.VideoCodec.h264, keyframe=False
            ),
        ]
        with client.open_streamer(channel.key) as s:
            with client.open_writer(sy.Timestamp.now(), channel.key) as w:
                w.write(channel.key, [f.encode() for f in sent])
                frame = s.read(timeout=READ_TIMEOUT)
        assert frame is not None
        series = frame[channel.key]
        assert series.data_type == sy.DataType.VIDEO
        received = []
        for sample in series:
            assert isinstance(sample, bytes)
            received.append(sy.VideoSample.decode(sample))
        assert received == sent

    @pytest.mark.parametrize("data_type", [sy.DataType.BYTES, sy.DataType.VIDEO])
    def test_stream_one_bytes_value(
        self, data_type: sy.DataType, client: sy.Synnax
    ) -> None:
        """Should write one bytes value as one sample"""
        channel = client.channels.create(
            name=f"test_{random_name()}", data_type=data_type, virtual=True
        )
        sample = sy.VideoSample(
            data=b"\x00\x00\x00\x01\x67", codec=sy.VideoCodec.h264, keyframe=True
        ).encode()
        with client.open_streamer(channel.key) as s:
            with client.open_writer(sy.Timestamp.now(), channel.key) as w:
                w.write(channel.key, sample)
                frame = s.read(timeout=READ_TIMEOUT)
        assert frame is not None
        assert list(frame[channel.key]) == [sample]

    def test_basic_stream_stored_channel(
        self,
        stored_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should stream the samples of a stored channel with their time"""
        data = stored_channel
        with client.open_streamer(channels=[data.name]) as s:
            with client.open_writer(sy.Timestamp.now(), channels=data) as w:
                for i in range(10):
                    ts = sy.Timestamp.now()
                    value = np.random.rand(1)
                    w.write(pd.DataFrame({"time": ts, data.name: value}))
                    frame = s.read(timeout=READ_TIMEOUT)
                    assert frame is not None, f"read {i} timed out"
                    assert frame.time(data.name)[0] == ts
                    assert frame[data.name][0] == value

    def test_basic_stream_multiple_writers(
        self,
        stored_channel: sy.Channel,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        data = stored_channel
        start = sy.Timestamp.now()
        with (
            client.open_streamer(channels=[data.name, virtual_channel.name]) as s,
            client.open_writer(start, channels=data) as data_writer,
        ):
            with client.open_writer(
                start,
                channels=virtual_channel,
            ) as virtual_writer:
                for i in range(10):
                    ts = sy.Timestamp.now()
                    value = np.random.rand(1)
                    v_value = np.random.rand(1)
                    data_writer.write(pd.DataFrame({"time": ts, data.name: value}))
                    virtual_writer.write(pd.DataFrame({virtual_channel.name: v_value}))
                    for _ in range(2):
                        frame = s.read(timeout=READ_TIMEOUT)
                        assert frame is not None, f"read {i} timed out"
                        if frame.channels == [virtual_channel.name]:
                            assert frame[virtual_channel.name] == v_value
                        else:
                            assert frame.time(data.name)[0] == ts
                            assert frame[data.name][0] == value

    @pytest.mark.parametrize(
        ("excluded", "group", "delivered"),
        [(42, 42, False), (99, 42, True), (0, 0, True)],
    )
    def test_exclude_groups(
        self,
        excluded: int,
        group: int,
        delivered: bool,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should leave out the frames of a writer in an excluded group. No group is
        group 0, which cannot be excluded."""
        key = virtual_channel.key
        with (
            client.open_streamer(key, exclude_groups=[excluded]) as s,
            client.open_writer(sy.Timestamp.now(), key, group=group) as w,
        ):
            w.write({key: SAMPLES})
            frame = s.read(timeout=READ_TIMEOUT if delivered else 0.5)
        if delivered:
            assert frame is not None
            assert list(frame[key]) == SAMPLES
        else:
            assert frame is None

    def test_open_streamer_no_channels(self, client: sy.Synnax) -> None:
        """Should not throw an exception when a streamer is opened with no channels"""
        with client.open_streamer([]) as s:
            assert s.read(timeout=0.1) is None

    @pytest.mark.parametrize("keys", [[123], [0, 0, 0]])
    def test_open_streamer_channel_not_found(
        self, keys: list[int], client: sy.Synnax
    ) -> None:
        """Should refuse to open on a key that no channel has"""
        with pytest.raises(sy.NotFoundError), client.open_streamer(keys):
            pass

    @pytest.mark.parametrize(
        ("opened", "updates"),
        [(False, [True]), (True, [True]), (True, [False, True])],
        ids=["from no channel", "same channel", "after no channel"],
    )
    def test_update_channels(
        self,
        opened: bool,
        updates: list[bool],
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should read the frames of the channel that the last update holds"""
        channels = {True: [virtual_channel.key], False: []}
        with client.open_streamer(channels[opened]) as s:
            for update in updates:
                s.update(channels[update])
            frame = read_while_writing(client, s, virtual_channel)
            assert frame is not None
            assert np.array_equal(frame[virtual_channel.key], [1.0])

    def test_update_channels_rapid(
        self,
        stored_channel: sy.Channel,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        other_ch = create_stored(client, sy.DataType.FLOAT64)
        start = sy.Timestamp.now()
        channel_names = [stored_channel.name, other_ch.name, virtual_channel.name]
        curr_channels = [*channel_names]
        with client.open_streamer(channels=channel_names) as s:
            with client.open_writer(start, channels=channel_names) as writer:
                for i in range(300):
                    ts = sy.Timestamp.now()
                    value = np.random.rand(1)
                    writer.write(
                        {
                            "time": ts,
                            stored_channel.name: value,
                            other_ch.name: value,
                            virtual_channel.name: value,
                        }
                    )
                    if i % 50 == 0:
                        c = int((i % 150) / 50) + 1
                        curr_channels = channel_names[:c]
                        s.update(curr_channels)
                    frm = s.read(timeout=1)
                    assert frm is not None
                    for channel in curr_channels:
                        d = frm[channel]
                        if len(d) > 0:
                            assert len(d) == 1
                            assert d[0] == value

    # The upper bound only catches a read that ignores its timeout. A loaded CI runner
    # can wake a 0.1 s wait 0.15 s late, so a tight bound tests the scheduler. Windows
    # can end a timed wait up to one 15.6 ms timer tick early.
    @pytest.mark.parametrize("timeout", [0.1, 100 * sy.TimeSpan.MILLISECOND])
    def test_timeout(self, timeout: float | sy.TimeSpan, client: sy.Synnax) -> None:
        """Should return None once the timeout elapses"""
        with client.open_streamer([]) as s:
            start = time.monotonic()
            f = s.read(timeout=timeout)
            elapsed = time.monotonic() - start
            assert f is None
            assert 0.1 - 0.016 <= elapsed < 1

    @pytest.mark.parametrize(
        ("downsample_factor", "expected"),
        [
            (1, SAMPLES),
            (2, [1.0, 3.0, 5.0, 7.0, 9.0]),
            (10, [1.0]),
            (20, [1.0]),
        ],
    )
    def test_downsample(
        self,
        downsample_factor: int,
        expected: list[float],
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should keep every downsample_factor-th sample of a written frame"""
        with client.open_streamer(
            virtual_channel.key, downsample_factor=downsample_factor
        ) as s:
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
                assert_streams(s, w, virtual_channel.key, SAMPLES, expected)

    @staticmethod
    def _count_frames(
        streamer: sy.Streamer, writer: sy.Writer, key: sy.channel.Key, n: int
    ) -> int:
        expected = np.arange(n, dtype=np.float64)
        for value in expected:
            writer.write(key, value)
        received: list[float] = []
        frames = 0
        while len(received) < n:
            frame = streamer.read(timeout=READ_TIMEOUT)
            assert frame is not None, f"timed out after {len(received)} values"
            received.extend(frame[key].to_numpy())
            frames += 1
        assert np.array_equal(received, expected)
        return frames

    def test_throttle(self, virtual_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should merge the frames written in one throttle period into one frame"""
        n = 10
        with client.open_streamer(virtual_channel.key, throttle_rate=1) as s:
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
                frames = self._count_frames(s, w, virtual_channel.key, n)
        # A tick between two writes can split them across two frames.
        assert frames <= 2

    def test_no_throttle(self, virtual_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should send each written frame on its own without a throttle rate"""
        n = 10
        with client.open_streamer(virtual_channel.key) as s:
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
                assert self._count_frames(s, w, virtual_channel.key, n) == n

    @pytest.mark.multi_node
    def test_multi_node_stream_case_1(self) -> None:
        client = _connect_to_node(9090)
        _assert_streams_across_nodes(reader=client, writer=client)

    @pytest.mark.multi_node
    def test_multi_node_stream_case_2(self) -> None:
        _assert_streams_across_nodes(
            reader=_connect_to_node(9090), writer=_connect_to_node(9091)
        )


def _connect_to_node(port: int) -> sy.Synnax:
    return sy.Synnax(
        host="localhost",
        port=port,
        username="synnax",
        password="synnax-test-password",
        insecure=True,
    )


def _assert_streams_across_nodes(reader: sy.Synnax, writer: sy.Synnax) -> None:
    """Creates a channel that node 2 leases, writes a sample to it through writer,
    and checks that a streamer that reader opens receives it."""
    data = writer.channels.create(
        name="data", data_type=sy.DataType.FLOAT64, leaseholder=2
    )
    assert_eventually_channels_are_found(reader, [data.key])
    assert_eventually_channels_are_found(writer, [data.key])
    with (
        reader.open_streamer(data.key) as s,
        writer.open_writer(sy.Timestamp.now(), data.key) as w,
    ):
        w.write({"time": [sy.Timestamp.now()], data.key: [1]})
        f = s.read(timeout=1)
        assert f is not None
        assert f[data.key][0] == 1


@pytest.mark.framer
class TestAsyncStreamer:
    @pytest.mark.asyncio
    async def test_downsample(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should keep every downsample_factor-th sample of a written frame."""
        with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
            async with await client.open_async_streamer(
                virtual_channel.key, downsample_factor=2
            ) as s:
                w.write({virtual_channel.key: SAMPLES})
                async with asyncio.timeout(READ_TIMEOUT):
                    frame = await s.read()
                assert np.array_equal(frame[virtual_channel.key], SAMPLES[::2])

    @pytest.mark.asyncio
    async def test_timed_out_reads_lose_no_frame(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should read every frame in order while reads time out between them."""
        read: list[float] = []
        with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
            async with await client.open_async_streamer(virtual_channel.key) as s:
                async with asyncio.timeout(READ_TIMEOUT):
                    for sample in SAMPLES:
                        assert await s.read(timeout=0.0001) is None
                        w.write({virtual_channel.key: [sample]})
                        while len(read) == 0 or read[-1] != sample:
                            frame = await s.read(timeout=0.0001)
                            if frame is not None:
                                read.extend(frame[virtual_channel.key].to_numpy())
        assert read == SAMPLES

    @pytest.mark.asyncio
    async def test_update_channels(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should stream the new channels after an update."""
        with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
            async with await client.open_async_streamer([]) as s:
                await s.update(virtual_channel.key)
                frame: sy.Frame | None = None
                # The Core applies the update at some time after the call returns.
                async with asyncio.timeout(READ_TIMEOUT):
                    while frame is None:
                        w.write({virtual_channel.key: SAMPLES})
                        frame = await s.read(timeout=0.1)
                assert np.array_equal(frame[virtual_channel.key], SAMPLES)

    @pytest.mark.asyncio
    async def test_update_channels_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError for a channel that does not exist."""
        async with await client.open_async_streamer([]) as s:
            with pytest.raises(sy.NotFoundError):
                await s.update([123])


@pytest.mark.framer
@pytest.mark.streamer
class TestAsyncStreamerClose:
    @pytest.mark.asyncio
    async def test_close_with_unread_frames(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should close while frames the caller has not read are still queued."""
        s = await client.open_async_streamer(virtual_channel.key)
        write(client, virtual_channel, [1])
        write(client, virtual_channel, [2])
        async with asyncio.timeout(READ_TIMEOUT):
            frame = await s.read()
        assert list(frame[virtual_channel.key]) == [1]
        await asyncio.sleep(0.1)
        await s.close()

    @pytest.mark.asyncio
    async def test_timeout(self) -> None:
        """Should raise TimeoutError when the Core does not acknowledge the close and no
        read waits."""
        async with _open() as (s, core):
            core.stall()
            # Less than the time that the closing handshake waits for the Core.
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError):
                    await s.close(timeout=0.1)
            core.resume()


_EMPTY: dict[str, Any] = {"frame": {"keys": [], "series": []}}
_MISSED = {**_EMPTY, "missed": True}


class _StreamerCore(FakeCore):
    """Answers the open of a streamer with responses. An open with no response waits."""

    def __init__(
        self, *responses: dict[str, Any] | sy.Frame, keys: Sequence[int] = (1,)
    ) -> None:
        super().__init__(keys)
        self._responses = responses

    @override
    def end(self) -> dict[str, Any]:
        return _EMPTY

    @override
    async def answer(self, request: dict[str, Any]) -> None:
        if len(self.requests) == 1:
            for response in self._responses:
                if isinstance(response, sy.Frame):
                    await self.send_frame(response)
                else:
                    await self.send(response)


@asynccontextmanager
async def _open(
    *responses: dict[str, Any], unary: ChannelUnaryClient | None = None
) -> AsyncGenerator[tuple[AsyncStreamer, _StreamerCore]]:
    """Opens an async streamer on no channel, whose Core sends responses."""
    core = _StreamerCore(_EMPTY, *responses)
    async with connect(core, unary) as client:
        yield await client.open_async_streamer([]), core


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestAsyncStreamerOpen:
    """Specs that need no Core."""

    async def test_slow_channel_retrieve(self) -> None:
        """Should keep the event loop running while the channel retrieve waits."""
        unary = SlowUnaryClient()
        async with connect(_StreamerCore(_EMPTY), unary) as client:
            async with await client.open_async_streamer(1):
                assert unary.answers == [True]

    async def test_canceled_open(self) -> None:
        """Should free the connection at once when the open is canceled while the Core
        hangs."""
        core = _StreamerCore()
        async with connect(core) as client:
            opening = asyncio.create_task(client.open_async_streamer([]))
            await end_open(core, opening)
            assert opening.cancelled()

    async def test_failed_open(self) -> None:
        """Should free the connection at once when the answer to the open is not valid
        and the Core then hangs."""
        core = _StreamerCore()
        async with connect(core) as client:
            opening = asyncio.create_task(client.open_async_streamer([]))
            await end_open(core, opening, invalid=True)
            assert isinstance(opening.exception(), ValidationError)

    @pytest.mark.parametrize("factor", [0, 1, 2**32 - 1])
    async def test_options(self, factor: int) -> None:
        """Should send its options with the open and with each update."""
        core = _StreamerCore(_EMPTY)
        options: dict[str, Any] = {
            "downsample_factor": factor,
            "throttle_rate": 5,
            "exclude_groups": [3],
        }
        async with connect(core) as client:
            async with await client.open_async_streamer([], **options) as s:
                await s.update(1)
        opened, updated = core.requests
        options["ack_requested"] = False
        assert opened == {"keys": [], **options, "missed_requested": True}
        assert updated == {"keys": [1], **options, "missed_requested": False}

    @pytest.mark.parametrize("factor", [-1, -2, 2**32])
    async def test_downsample_out_of_range(self, factor: int) -> None:
        """Should refuse a factor that the unsigned wire field would read as another
        one."""
        refused = pytest.raises(
            sy.ValidationError,
            match="downsample_factor must be between 0 and 4294967295",
        )
        async with connect(_StreamerCore(_EMPTY)) as client:
            with refused:
                client.open_streamer([], downsample_factor=factor)
            with refused:
                await client.open_async_streamer([], downsample_factor=factor)


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestAsyncStreamerUpdate:
    """Specs that need no Core."""

    async def test_slow_channel_retrieve(self) -> None:
        """Should keep the event loop running while the channel retrieve waits."""
        unary = SlowUnaryClient()
        async with _open(unary=unary) as (s, _), s:
            await s.update(1)
            assert unary.answers == [True]

    async def test_overlapping_updates(self) -> None:
        """Should apply overlapping updates in call order when the first retrieve is
        slower."""
        unary = HeldUnaryClient(1)
        async with _open(unary=unary) as (s, core):
            async with s:
                first = asyncio.create_task(s.update(1))
                assert await asyncio.to_thread(unary.started.wait, READ_TIMEOUT)
                second = asyncio.create_task(s.update(2))
                # Gives the second update time to overtake the first.
                await asyncio.sleep(0.1)
                unary.release.set()
                await asyncio.gather(first, second)
        assert [r["keys"] for r in core.requests] == [[], [1], [2]]

    async def test_canceled_update(self) -> None:
        """Should leave the channels as they are when an update is canceled, and let the
        next update run."""
        unary = HeldUnaryClient(1)
        async with _open(unary=unary) as (s, core):
            async with s:
                update = asyncio.create_task(s.update(1))
                assert await asyncio.to_thread(unary.started.wait, READ_TIMEOUT)
                update.cancel()
                with pytest.raises(asyncio.CancelledError):
                    await update
                async with asyncio.timeout(READ_TIMEOUT):
                    await s.update(2)
                unary.release.set()
        assert [r["keys"] for r in core.requests] == [[], [2]]

    async def test_read_and_close_during_update(self) -> None:
        """Should read and close while an update waits for its retrieve."""
        unary = HeldUnaryClient(1)
        async with _open(_EMPTY, unary=unary) as (s, core):
            update = asyncio.create_task(s.update(1))
            assert await asyncio.to_thread(unary.started.wait, READ_TIMEOUT)
            async with asyncio.timeout(1):
                assert await s.read() is not None
                await s.close()
                await core.closed.wait()
            assert not update.done()
            unary.release.set()
            with pytest.raises(EOF):
                await update

    async def test_read_after_update(self) -> None:
        """Should drop the channels of a frame that the Core sent before it applied the
        update."""
        frame = sy.Frame({1: sy.Series([1.0]), 2: sy.Series([2.0])})
        core = _StreamerCore(_EMPTY, frame, keys=[1, 2])
        async with connect(core, SlowUnaryClient("a", "b")) as client:
            async with await client.open_async_streamer([1, 2]) as s:
                await s.update(1)
                read = await s.read()
        assert read.channels == [1]
        assert list(read[1]) == [1]


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestAsyncStreamerRead:
    """Specs that need no Core."""

    @pytest.mark.parametrize("timeout", [0, 10 * sy.TimeSpan.MILLISECOND])
    async def test_timeout(self, timeout: sy.CrudeTimeSpan) -> None:
        """Should return None when no frame arrives within the timeout, or only a missed
        marker."""
        async with _open(_EMPTY, _MISSED) as (s, _), s:
            assert await s.read(timeout=1) is not None
            assert await s.read(timeout=timeout) is None

    async def test_overlapping_reads(self) -> None:
        """Should count the wait for another read against the timeout."""
        async with _open() as (s, _):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            async with asyncio.timeout(5):
                assert await s.read(timeout=0.1) is None
                assert not reader.done()
                await s.close()
                with pytest.raises(EOF):
                    await reader


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestStreamerLoop:
    """Specs that need no Core."""

    async def _count(self, error: dict[str, Any] | None) -> int:
        """Loops over a streamer that gets two frames, and then a close with error."""
        core = _StreamerCore(_EMPTY, _EMPTY, _EMPTY)
        async with connect(core) as client, asyncio.timeout(5):
            s = await asyncio.to_thread(client.open_streamer, [])
            count, _ = await asyncio.gather(
                asyncio.to_thread(lambda: sum(1 for _ in s)), core.close(error)
            )
            return count

    async def test_ends_when_the_stream_closes(self) -> None:
        """Should end a for loop when the Core closes the stream."""
        assert await self._count(None) == 2

    async def test_raises_an_error(self) -> None:
        """Should raise the error that closes the stream from a for loop."""
        error = freighter.EXCEPTION_PROVIDER.encode(freighter.Interrupted("stopping"))
        assert error is not None
        with pytest.raises(freighter.Interrupted, match="stopping"):
            await self._count(error.model_dump())


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestAsyncStreamerCloseDuringRead:
    """Specs that need no Core."""

    async def test_waiting_read(self) -> None:
        """Should raise EOF from the waiting read, and free the connection."""
        async with _open() as (s, core):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            async with asyncio.timeout(5):
                await s.close()
                with pytest.raises(EOF):
                    await reader
                await core.closed.wait()
                await s.close()

    async def test_waiting_loop(self) -> None:
        """Should end an async for loop that waits for a frame."""
        async with _open() as (s, _):

            async def read() -> int:
                return len([f async for f in s])

            reader = asyncio.create_task(read())
            await asyncio.sleep(0.05)
            async with asyncio.timeout(5):
                await s.close()
                assert await reader == 0

    async def test_canceled_read(self) -> None:
        """Should close while a canceled read has not stopped yet."""
        async with _open() as (s, core):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            reader.cancel()
            async with asyncio.timeout(5):
                await s.close()
                await core.closed.wait()
            with pytest.raises(asyncio.CancelledError):
                await reader

    async def test_timeout(self) -> None:
        """Should keep the timeout, free the connection, and end the waiting read when
        the Core does not answer."""
        async with _open() as (s, core):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            core.stall()
            # Less than the time that the closing handshake waits for the Core.
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError):
                    await s.close(timeout=0.1)
                with pytest.raises(EOF):
                    await reader
                await s.close()
                core.resume()
                await core.closed.wait()

    async def test_canceled_close(self) -> None:
        """Should free the connection and end the waiting read when the close is
        canceled."""
        async with _open() as (s, core):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            core.stall()
            close = asyncio.create_task(s.close())
            await asyncio.sleep(0.05)
            close.cancel()
            _, waiting = await asyncio.wait([close, reader], timeout=5)
            core.resume()
            assert not waiting
            assert close.cancelled()
            with pytest.raises(EOF):
                await reader
            async with asyncio.timeout(5):
                await core.closed.wait()


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestStreamerMissed:
    """Specs that need no Core."""

    @pytest.mark.parametrize("is_async", [False, True])
    @pytest.mark.parametrize("callback", [False, True])
    async def test_missed_marker(
        self, is_async: bool, callback: bool, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should ask for the markers, warn and call on_missed for each one, and give
        the frame after it."""
        on_missed = Mock() if callback else None
        sent = sy.Frame({1: sy.Series([1.0])})
        core = _StreamerCore(_EMPTY, _MISSED, sent)

        def read(client: sy.framer.Client) -> None:
            with client.open_streamer(1, on_missed=on_missed) as s:
                frame = s.read(timeout=READ_TIMEOUT)
                assert frame is not None
                assert list(frame[1]) == [1]
                assert s.read(timeout=0) is None

        with caplog.at_level(logging.WARNING):
            async with connect(core, SlowUnaryClient("a")) as client:
                if is_async:
                    async with await client.open_async_streamer(
                        1, on_missed=on_missed
                    ) as s:
                        frame = await s.read(timeout=READ_TIMEOUT)
                        assert frame is not None
                        assert list(frame[1]) == [1]
                        assert await s.read(timeout=0) is None
                else:
                    await asyncio.to_thread(read, client)
        assert core.requests[0]["missed_requested"] is True
        (warning,) = caplog.records
        assert "fell behind" in warning.message
        if on_missed is not None:
            on_missed.assert_called_once_with()


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestStreamerClose:
    """Specs that need no Core."""

    async def test_timeout_closes_connection(self) -> None:
        """Should close the connection when the Core does not acknowledge the close
        within the timeout, with no wait for the closing handshake."""
        core = _StreamerCore(_EMPTY)
        async with connect(core) as client:
            s = await asyncio.to_thread(client.open_streamer, [])
            core.stall()
            # Less than the time that the closing handshake waits for the Core.
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError):
                    await asyncio.to_thread(s.close, timeout=0.1)
            core.resume()
            async with asyncio.timeout(5):
                await core.closed.wait()

    async def test_close_after_timeout(self) -> None:
        """Should do nothing on a close after a close that timed out, and raise EOF on a
        read."""
        core = _StreamerCore(_EMPTY)
        async with connect(core) as client:
            s = await asyncio.to_thread(client.open_streamer, [])
            core.stall()
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError):
                    await asyncio.to_thread(s.close, timeout=0.1)
                await asyncio.to_thread(s.close)
                with pytest.raises(EOF):
                    await asyncio.to_thread(s.read)
            core.resume()
