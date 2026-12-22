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
import logging
import threading
import time
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager, suppress
from typing import Any
from unittest.mock import Mock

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
    AsyncMiddleware,
    AsyncStream,
    AsyncWebsocketClient,
    Middleware,
    Stream,
    UnaryClient,
)
from synnax.channel.retrieve import Retriever
from synnax.framer.adapter import ReadFrameAdapter
from synnax.framer.client import Client as FramerClient
from synnax.framer.codec import LOW_PERF_SPECIAL_CHAR
from synnax.framer.streamer import AsyncStreamer
from tests.channel import assert_eventually_channels_are_found
from tests.framer import FakeUnaryClient, SlowUnaryClient, framer_client
from x.codec import Codec, JSONCodec
from x.exceptions import Registry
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

    def test_basic_stream_indexed_pair(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
    ) -> None:
        idx, data = indexed_pair
        """Should correctly stream data from a virtual/index channel pair"""
        with client.open_streamer(channels=[idx.name, data.name]) as s:
            with client.open_writer(sy.Timestamp.now(), channels=indexed_pair) as w:
                for i in range(10):
                    ts = sy.Timestamp.now()
                    value = np.random.rand(1)
                    w.write(pd.DataFrame({idx.name: ts, data.name: value}))
                    frame = s.read(timeout=READ_TIMEOUT)
                    assert frame is not None, f"read {i} timed out"
                    assert frame[idx.name][0] == ts
                    assert frame[data.name][0] == value

    def test_basic_stream_multiple_writers(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        idx, data = indexed_pair
        start = sy.Timestamp.now()
        with (
            client.open_streamer(
                channels=[idx.name, data.name, virtual_channel.name]
            ) as s,
            client.open_writer(start, channels=indexed_pair) as idx_writer,
        ):
            with client.open_writer(
                start,
                channels=virtual_channel,
            ) as virtual_writer:
                for i in range(10):
                    ts = sy.Timestamp.now()
                    value = np.random.rand(1)
                    v_value = np.random.rand(1)
                    idx_writer.write(pd.DataFrame({idx.name: ts, data.name: value}))
                    virtual_writer.write(pd.DataFrame({virtual_channel.name: v_value}))
                    for _ in range(2):
                        frame = s.read(timeout=READ_TIMEOUT)
                        assert frame is not None, f"read {i} timed out"
                        if len(frame.channels) == 1:
                            assert frame[virtual_channel.name] == v_value
                        else:
                            assert frame[idx.name][0] == ts
                            assert frame[data.name][0] == value

    def test_exclude_groups(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should filter out frames from a writer whose group matches exclude_groups"""
        group_id = 42
        with client.open_streamer(virtual_channel.key, exclude_groups=[group_id]) as s:
            with client.open_writer(
                sy.Timestamp.now(),
                virtual_channel.key,
                group=group_id,
            ) as w:
                data = np.random.rand(10).astype(np.float64)
                w.write(pd.DataFrame({virtual_channel.key: data}))
                frame = s.read(timeout=0.5)
                assert frame is None

    def test_exclude_groups_non_matching(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should deliver frames from a writer whose group does not match
        exclude_groups"""
        with client.open_streamer(virtual_channel.key, exclude_groups=[99]) as s:
            with client.open_writer(
                sy.Timestamp.now(),
                virtual_channel.key,
                group=42,
            ) as w:
                data = np.random.rand(10).astype(np.float64)
                assert_streams(s, w, virtual_channel.key, data)

    def test_exclude_groups_zero_group_always_delivered(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should deliver frames from a writer with group=0 even if 0 is in
        exclude_groups"""
        with client.open_streamer(virtual_channel.key, exclude_groups=[0]) as s:
            with client.open_writer(
                sy.Timestamp.now(),
                virtual_channel.key,
            ) as w:
                data = np.random.rand(10).astype(np.float64)
                assert_streams(s, w, virtual_channel.key, data)

    def test_open_streamer_no_channels(self, client: sy.Synnax) -> None:
        """Should not throw an exception when a streamer is opened with no channels"""
        with client.open_streamer([]) as s:
            assert s.read(timeout=0.1) is None

    def test_open_streamer_channel_not_found(self, client: sy.Synnax) -> None:
        """Should throw an exception when a streamer is opened with an unknown
        channel
        """
        with pytest.raises(sy.NotFoundError), client.open_streamer([123]):
            pass

    def test_open_streamer_channel_key_zero(self, client: sy.Synnax) -> None:
        """Should throw an exception when a streamer is opened with a channel key of
        zero"""
        with pytest.raises(sy.NotFoundError), client.open_streamer([0, 0, 0]):
            pass

    def test_update_channels(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should update the list of channels to stream"""
        with client.open_streamer([]) as s:
            s.update_channels([virtual_channel.key])
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
                data = np.random.rand(1).astype(np.float64)
                assert_streams(s, w, virtual_channel.key, data)

    def test_update_same_channels(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should read frames after setting the channels the streamer already has"""
        with client.open_streamer(virtual_channel.key) as s:
            s.update_channels([virtual_channel.key])
            frame = read_while_writing(client, s, virtual_channel)
            assert frame is not None
            assert np.array_equal(frame[virtual_channel.key], [1.0])

    def test_update_channels_after_none(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should read frames of the channels set after an empty set of channels"""
        with client.open_streamer(virtual_channel.key) as s:
            s.update_channels([])
            s.update_channels([virtual_channel.key])
            frame = read_while_writing(client, s, virtual_channel)
            assert frame is not None
            assert np.array_equal(frame[virtual_channel.key], [1.0])

    def test_update_channels_rapid(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        idx, data_ch = indexed_pair
        start = sy.Timestamp.now()
        channel_names = [idx.name, data_ch.name, virtual_channel.name]
        curr_channels = [*channel_names]
        with client.open_streamer(channels=channel_names) as s:
            with client.open_writer(start, channels=channel_names) as writer:
                for i in range(300):
                    ts = sy.Timestamp.now()
                    value = np.random.rand(1)
                    writer.write(
                        {
                            idx.name: ts,
                            data_ch.name: value,
                            virtual_channel.name: value,
                        }
                    )
                    if i % 50 == 0:
                        c = int((i % 150) / 50) + 1
                        curr_channels = channel_names[:c]
                        s.update_channels(curr_channels)
                    frm = s.read(timeout=1)
                    assert frm is not None
                    for channel in curr_channels:
                        d = frm[channel]
                        if len(d) > 0:
                            assert len(d) == 1
                            assert d[0] == (ts if channel == idx.name else value)

    # The upper bound only catches a read that ignores its timeout. A loaded CI runner
    # can wake a 0.1 s wait 0.15 s late, so a tight bound tests the scheduler. Windows
    # can end a timed wait up to one 15.6 ms timer tick early.
    def test_timeout_seconds(self, client: sy.Synnax) -> None:
        """Should return None once the timeout elapses"""
        with client.open_streamer([]) as s:
            start = time.monotonic()
            f = s.read(timeout=0.1)
            elapsed = time.monotonic() - start
            assert f is None
            assert 0.1 - 0.016 <= elapsed < 1

    def test_timeout_timespan(self, client: sy.Synnax) -> None:
        """Should return None once a TimeSpan timeout elapses"""
        with client.open_streamer([]) as s:
            start = time.monotonic()
            f = s.read(timeout=100 * sy.TimeSpan.MILLISECOND)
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

    def test_downsample_negative(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        with pytest.raises(
            sy.ValidationError,
            match="downsample_factor must be between 0 and 4294967295",
        ):
            with client.open_streamer(virtual_channel.key, downsample_factor=-1):
                ...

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
    """Creates channels that node 2 leases, writes a sample to them through writer,
    and checks that a streamer that reader opens receives it."""
    idx = writer.channels.create(
        name="idx", data_type=sy.DataType.TIMESTAMP, is_index=True, leaseholder=2
    )
    data = writer.channels.create(
        name="data", data_type=sy.DataType.FLOAT64, index=idx.key, leaseholder=2
    )
    assert_eventually_channels_are_found(reader, [idx.key, data.key])
    assert_eventually_channels_are_found(writer, [idx.key, data.key])
    with (
        reader.open_streamer(data.key) as s,
        writer.open_writer(sy.Timestamp.now(), [idx.key, data.key]) as w,
    ):
        w.write({idx.key: [sy.Timestamp.now()], data.key: [1]})
        f = s.read(timeout=1)
        assert f is not None
        assert f[data.key][0] == 1


@pytest.mark.framer
class TestAsyncStreamer:
    @pytest.mark.asyncio
    @pytest.mark.parametrize(
        ("downsample_factor", "expected"),
        [
            (1, SAMPLES),
            (2, [1.0, 3.0, 5.0, 7.0, 9.0]),
            (10, [1.0]),
            (20, [1.0]),
        ],
    )
    async def test_basic_stream(
        self,
        downsample_factor: int,
        expected: list[float],
        virtual_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should downsample a streamed frame by the given factor."""
        with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as w:
            async with await client.open_async_streamer(
                virtual_channel.key, downsample_factor=downsample_factor
            ) as s:
                w.write(pd.DataFrame({virtual_channel.key: SAMPLES}))
                async with asyncio.timeout(READ_TIMEOUT):
                    frame = await s.read()
                assert np.array_equal(frame[virtual_channel.key], expected)

    @pytest.mark.asyncio
    async def test_downsample_negative(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should reject a negative downsample factor."""
        with pytest.raises(
            sy.ValidationError,
            match="downsample_factor must be between 0 and 4294967295",
        ):
            await client.open_async_streamer(virtual_channel.key, downsample_factor=-1)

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
                await s.update_channels(virtual_channel.key)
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
                await s.update_channels([123])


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


# The response that acknowledges an open, and a frame with no samples.
_EMPTY: dict[str, Any] = {"frame": {"keys": [], "series": []}}


class _FakeStream[S: BaseModel]:
    """Replays responses as the Core sends them."""

    def __init__(
        self,
        res_t: type[S],
        responses: list[dict[str, Any]],
        sent: list[BaseModel],
    ) -> None:
        self._res_t = res_t
        self._responses = responses
        self._sent = sent

    def send(self, request: BaseModel) -> None:
        self._sent.append(request)

    def receive(self, *, timeout: float | None = None) -> S:
        if len(self._responses) == 0:
            raise TimeoutError
        return self._res_t.model_validate(self._responses.pop(0))

    def received(self) -> bool:
        return False

    def close_send(self) -> None:
        pass

    def close(self) -> None:
        pass


class _FakeAsyncStream[S: BaseModel]:
    """Replays responses as the Core sends them."""

    def __init__(
        self,
        res_t: type[S],
        responses: list[dict[str, Any]],
        sent: list[BaseModel],
    ) -> None:
        self._res_t = res_t
        self._responses = responses
        self._sent = sent

    async def send(self, request: BaseModel) -> None:
        self._sent.append(request)

    async def receive(self, *, timeout: float | None = None) -> S:
        if len(self._responses) == 0:
            raise TimeoutError
        return self._res_t.model_validate(self._responses.pop(0))

    def received(self) -> bool:
        return False

    async def close_send(self) -> None:
        pass

    async def close(self) -> None:
        pass


class _FakeAsyncStreamClient:
    def __init__(self, responses: list[dict[str, Any]]) -> None:
        self._responses = responses
        self.sent: list[BaseModel] = []

    def use(self, *middleware: AsyncMiddleware) -> None:
        pass

    def with_codec(self, codec: Codec) -> "_FakeAsyncStreamClient":
        return self

    async def stream[Q: BaseModel, R: BaseModel](
        self, target: str, req_t: type[Q], res_t: type[R]
    ) -> AsyncStream[Q, R]:
        return _FakeAsyncStream(res_t, self._responses, self.sent)


class _FakeStreamClient:
    def __init__(self, responses: list[dict[str, Any]]) -> None:
        self._responses = responses
        self.sent: list[BaseModel] = []

    def use(self, *middleware: Middleware) -> None:
        pass

    def with_codec(self, codec: Codec) -> "_FakeStreamClient":
        return self

    def stream[Q: BaseModel, R: BaseModel](
        self, target: str, req_t: type[Q], res_t: type[R]
    ) -> Stream[Q, R]:
        return _FakeStream(res_t, self._responses, self.sent)


class _BlockedUnaryClient:
    """Answers a channel retrieve with the channels of its keys. A retrieve of channel 1
    sets started, then waits for release.
    """

    def __init__(self) -> None:
        self.started = threading.Event()
        self.release = threading.Event()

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
        keys = req.model_dump()["where"]["key"]["in_"]
        if 1 in keys:
            self.started.set()
            assert self.release.wait(READ_TIMEOUT)
        return res_t.model_validate(
            {
                "channels": [
                    {"key": k, "name": f"ch{k}", "data_type": "float64"} for k in keys
                ]
            }
        )


def _fake_framer_client(
    responses: list[dict[str, Any]], unary: UnaryClient | None = None
) -> FramerClient:
    return framer_client(
        stream_client=_FakeStreamClient(responses),
        async_client=_FakeAsyncStreamClient(responses),
        unary=unary or FakeUnaryClient(),
    )


@pytest.mark.framer
@pytest.mark.streamer
class TestAsyncStreamerOpen:
    @pytest.mark.asyncio
    async def test_slow_channel_retrieve(self) -> None:
        """Should keep the event loop running while the channel retrieve waits."""
        empty: dict[str, Any] = {"frame": {"keys": [], "series": []}}
        unary = SlowUnaryClient()
        client = _fake_framer_client([empty], unary)
        await client.open_async_streamer(1)
        assert unary.answers == [True]

    @pytest.mark.asyncio
    async def test_canceled_open(self) -> None:
        """Should free the connection at once when the open is canceled while the Core
        hangs."""
        async with _serve_streamer(hang=True) as (s, server):
            opening = asyncio.create_task(s._open())
            async with asyncio.timeout(5):
                await server.hung.wait()
            opening.cancel()
            # Less than the time that the closing handshake waits for the Core.
            _, waiting = await asyncio.wait([opening], timeout=5)
            server.resume()
            assert not waiting
            assert opening.cancelled()
            async with asyncio.timeout(5):
                await server.closed.wait()


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestAsyncStreamerOptions:
    async def _open(
        self, responses: list[dict[str, Any]], unary: UnaryClient | None = None
    ) -> tuple[AsyncStreamer, _FakeAsyncStreamClient]:
        client = _FakeAsyncStreamClient(responses)
        s = AsyncStreamer(
            client=client,
            adapter=ReadFrameAdapter(Retriever(client=unary or SlowUnaryClient())),
            downsample_factor=2,
            throttle_rate=5,
            exclude_groups=[3],
        )
        await s._open()
        return s, client

    async def test_read_timeout(self) -> None:
        """Should return None when no frame arrives within the timeout."""
        s, _ = await self._open([_EMPTY, _EMPTY])
        assert await s.read(timeout=1) is not None
        assert await s.read(timeout=0) is None

    async def test_read_timeout_after_missed(self) -> None:
        """Should return None when only a missed marker arrives."""
        s, _ = await self._open([_EMPTY, {**_EMPTY, "missed": True}])
        assert await s.read(timeout=10 * sy.TimeSpan.MILLISECOND) is None

    async def test_close_timeout(self) -> None:
        """Should raise TimeoutError when the Core does not acknowledge the close."""
        s, _ = await self._open([_EMPTY])
        with pytest.raises(TimeoutError):
            await s.close(timeout=0.1)

    async def test_update_channels(self) -> None:
        """Should send the new channels with the same options, and keep the event loop
        running while the channel retrieve waits."""
        unary = SlowUnaryClient()
        s, client = await self._open([_EMPTY], unary)
        await s.update_channels(1)
        assert unary.answers == [True]
        opened, updated = (r.model_dump() for r in client.sent)
        assert updated == {**opened, "keys": [1], "missed_requested": False}

    async def test_overlapping_updates(self) -> None:
        """Should apply overlapping updates in call order when the first retrieve is
        slower."""
        unary = _BlockedUnaryClient()
        s, client = await self._open([_EMPTY], unary)
        first = asyncio.create_task(s.update_channels(1))
        assert await asyncio.to_thread(unary.started.wait, READ_TIMEOUT)
        second = asyncio.create_task(s.update_channels(2))
        # Gives the second update time to overtake the first.
        await asyncio.sleep(0.1)
        unary.release.set()
        await asyncio.gather(first, second)
        assert [r.model_dump()["keys"] for r in client.sent] == [[], [1], [2]]

    async def test_canceled_update(self) -> None:
        """Should leave the channels as they are when an update is canceled, and let the
        next update run."""
        unary = _BlockedUnaryClient()
        s, client = await self._open([_EMPTY], unary)
        update = asyncio.create_task(s.update_channels(1))
        assert await asyncio.to_thread(unary.started.wait, READ_TIMEOUT)
        update.cancel()
        with pytest.raises(asyncio.CancelledError):
            await update
        async with asyncio.timeout(READ_TIMEOUT):
            await s.update_channels(2)
        unary.release.set()
        assert [r.model_dump()["keys"] for r in client.sent] == [[], [2]]

    async def test_read_and_close_during_update(self) -> None:
        """Should read and close while an update waits for its retrieve."""
        unary = _BlockedUnaryClient()
        s, _ = await self._open([_EMPTY, _EMPTY], unary)
        update = asyncio.create_task(s.update_channels(1))
        assert await asyncio.to_thread(unary.started.wait, READ_TIMEOUT)
        async with asyncio.timeout(1):
            assert await s.read() is not None
            with pytest.raises(TimeoutError):
                await s.close(timeout=0.1)
        assert not update.done()
        unary.release.set()
        await update

    async def test_read_after_update(self) -> None:
        """Should drop the channels of a frame that the Core sent before it applied the
        update."""
        late = {
            "frame": {
                "keys": [1, 2],
                "series": [
                    {"data_type": "float64", "data": sy.Series([float(k)]).data}
                    for k in (1, 2)
                ],
            }
        }
        s, _ = await self._open([_EMPTY, late])
        await s.update_channels(1)
        frame = await s.read()
        assert frame.channels == [1]
        assert list(frame[1]) == [1]


class _StreamServer:
    """Plays the Core for one streamer that gets no frames. With hang, it stops at the
    first request and sets hung."""

    def __init__(self, *, hang: bool) -> None:
        self._hang = hang
        self.hung = asyncio.Event()
        self.closed = asyncio.Event()
        self._ws: ServerConnection | None = None

    async def handle(self, ws: ServerConnection) -> None:
        self._ws = ws
        # A client that drops the connection fails the next send.
        with suppress(ConnectionClosed):
            await self._answer(ws)
        await ws.wait_closed()
        self.closed.set()

    async def _answer(self, ws: ServerConnection) -> None:
        await self._send(ws, {"type": "open"})
        async for msg in ws:
            if json.loads(msg)["type"] == "close":
                await self._send(ws, {"type": "close", "payload": _EMPTY})
                break
            if self._hang:
                self.stall()
                self.hung.set()
                return
            await self._send(ws, {"type": "data", "payload": _EMPTY})

    def stall(self) -> None:
        """Stops the server from reading, as a Core that hangs does."""
        assert self._ws is not None
        self._ws.transport.pause_reading()

    def resume(self) -> None:
        assert self._ws is not None
        self._ws.transport.resume_reading()

    async def _send(self, ws: ServerConnection, msg: dict[str, Any]) -> None:
        await ws.send(bytes([LOW_PERF_SPECIAL_CHAR]) + json.dumps(msg).encode())


@asynccontextmanager
async def _serve_streamer(
    *, hang: bool = False
) -> AsyncGenerator[tuple[AsyncStreamer, _StreamServer]]:
    """Opens an async streamer on a _StreamServer. With hang, the caller opens it."""
    server = _StreamServer(hang=hang)
    async with serve(server.handle, "127.0.0.1", 0) as srv:
        port = next(iter(srv.sockets)).getsockname()[1]
        s = AsyncStreamer(
            client=AsyncWebsocketClient(
                encoder=JSONCodec(),
                registry=Registry(),
                base_url=URL(host="127.0.0.1", port=port),
            ),
            adapter=ReadFrameAdapter(Retriever(client=FakeUnaryClient())),
            downsample_factor=1,
        )
        if not hang:
            await s._open()
        yield s, server


@pytest.mark.framer
@pytest.mark.streamer
@pytest.mark.asyncio
class TestAsyncStreamerCloseDuringRead:
    async def test_waiting_read(self) -> None:
        """Should raise EOF from the waiting read, and free the connection."""
        async with _serve_streamer() as (s, server):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            async with asyncio.timeout(5):
                await s.close()
                with pytest.raises(EOF):
                    await reader
                await server.closed.wait()
                await s.close()

    async def test_waiting_loop(self) -> None:
        """Should end an async for loop that waits for a frame."""
        async with _serve_streamer() as (s, _):

            async def read() -> int:
                return len([f async for f in s])

            reader = asyncio.create_task(read())
            await asyncio.sleep(0.05)
            async with asyncio.timeout(5):
                await s.close()
                assert await reader == 0

    async def test_canceled_read(self) -> None:
        """Should close while a canceled read has not stopped yet."""
        async with _serve_streamer() as (s, server):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            reader.cancel()
            async with asyncio.timeout(5):
                await s.close()
                await server.closed.wait()
            with pytest.raises(asyncio.CancelledError):
                await reader

    async def test_timeout(self) -> None:
        """Should keep the timeout, free the connection, and end the waiting read when
        the Core does not answer."""
        async with _serve_streamer() as (s, server):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            server.stall()
            # Less than the time that the closing handshake waits for the Core.
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError):
                    await s.close(timeout=0.1)
                with pytest.raises(EOF):
                    await reader
                await s.close()
                server.resume()
                await server.closed.wait()

    async def test_canceled_close(self) -> None:
        """Should free the connection and end the waiting read when the close is
        canceled."""
        async with _serve_streamer() as (s, server):
            reader = asyncio.create_task(s.read())
            await asyncio.sleep(0.05)
            server.stall()
            close = asyncio.create_task(s.close())
            await asyncio.sleep(0.05)
            close.cancel()
            _, waiting = await asyncio.wait([close, reader], timeout=5)
            server.resume()
            assert not waiting
            assert close.cancelled()
            with pytest.raises(EOF):
                await reader
            async with asyncio.timeout(5):
                await server.closed.wait()

    async def test_overlapping_reads(self) -> None:
        """Should count the wait for another read against the timeout."""
        async with _serve_streamer() as (s, _):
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
class TestStreamerMissed:
    def test_open_streamer_on_missed(self) -> None:
        """Should pass on_missed from open_streamer to the streamer."""
        empty: dict[str, Any] = {"frame": {"keys": [], "series": []}}
        on_missed = Mock()
        client = _fake_framer_client([empty, {**empty, "missed": True}, empty])
        s = client.open_streamer([], on_missed=on_missed)
        assert s.read(timeout=1) is not None
        on_missed.assert_called_once()

    @pytest.mark.asyncio
    async def test_open_async_streamer_on_missed(self) -> None:
        """Should pass on_missed from open_async_streamer to the streamer."""
        empty: dict[str, Any] = {"frame": {"keys": [], "series": []}}
        on_missed = Mock()
        client = _fake_framer_client([empty, {**empty, "missed": True}, empty])
        s = await client.open_async_streamer([], on_missed=on_missed)
        await s.read()
        on_missed.assert_called_once()

    def test_missed_marker(self, caplog: pytest.LogCaptureFixture) -> None:
        """Should warn and call on_missed for a missed marker, then keep reading."""
        empty: dict[str, Any] = {"frame": {"keys": [], "series": []}}
        missed = 0

        def on_missed() -> None:
            nonlocal missed
            missed += 1

        client = _FakeStreamClient([empty, {**empty, "missed": True}, empty])
        s = sy.Streamer(
            client=client,
            adapter=ReadFrameAdapter(Retriever(client=FakeUnaryClient())),
            on_missed=on_missed,
        )
        assert client.sent[0].model_dump()["missed_requested"] is True
        with caplog.at_level(logging.WARNING):
            assert s.read(timeout=1) is not None
        assert missed == 1
        assert "fell behind" in caplog.text
        assert s.read(timeout=0) is None

    def test_missed_marker_without_callback(
        self, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should only warn for a missed marker when no callback is set."""
        empty: dict[str, Any] = {"frame": {"keys": [], "series": []}}
        s = sy.Streamer(
            client=_FakeStreamClient([empty, {**empty, "missed": True}, empty]),
            adapter=ReadFrameAdapter(Retriever(client=FakeUnaryClient())),
        )
        with caplog.at_level(logging.WARNING):
            assert s.read(timeout=1) is not None
        assert "fell behind" in caplog.text

    @pytest.mark.asyncio
    async def test_async_missed_marker(self, caplog: pytest.LogCaptureFixture) -> None:
        """Should warn and call on_missed for a missed marker on an async streamer."""
        empty: dict[str, Any] = {"frame": {"keys": [], "series": []}}
        missed = 0

        def on_missed() -> None:
            nonlocal missed
            missed += 1

        s = AsyncStreamer(
            client=_FakeAsyncStreamClient([empty, {**empty, "missed": True}, empty]),
            adapter=ReadFrameAdapter(Retriever(client=FakeUnaryClient())),
            downsample_factor=1,
            on_missed=on_missed,
        )
        await s._open()
        with caplog.at_level(logging.WARNING):
            await s.read()
        assert missed == 1
        assert "fell behind" in caplog.text
