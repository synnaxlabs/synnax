#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import asyncio
import logging
import time
from collections.abc import Callable, Coroutine
from functools import partial
from typing import Any, overload, override

from pydantic import BaseModel

import synnax.channel.payload as channel
from freighter import (
    EOF,
    AsyncStream,
    AsyncStreamClient,
    Stream,
    StreamClient,
)
from freighter.transport import P
from synnax.framer.adapter import ReadFrameAdapter
from synnax.framer.codec import LOW_PERF_SPECIAL_CHAR, WSCodec
from synnax.framer.common import (
    drain,
    drop,
    drop_on_failure,
    validate_downsample_factor,
)
from synnax.framer.frame import Frame, FramePayload
from synnax.telem import CrudeTimeSpan, TimeSpan
from x.params import deprecate_positional

_logger = logging.getLogger(__name__)


class _Request(BaseModel):
    keys: list[channel.Key]
    downsample_factor: int
    throttle_rate: float | None = None
    exclude_groups: list[int] = []
    missed_requested: bool = False
    units: channel.UnitSelection | None = None
    ack_requested: bool = False


class _Response(BaseModel):
    frame: FramePayload
    missed: bool = False
    ack: bool = False
    # The unit of each channel, in the reply to an open and in an ack.
    units: channel.UnitSelection | None = None


def _report_missed(on_missed: Callable[[], None] | None) -> None:
    _logger.warning(
        "the streamer missed changes because it fell behind or because the caller's "
        "access changed; if it fell behind, read faster or stream fewer channels"
    )
    if on_missed is not None:
        on_missed()


def _until(end: float | None) -> float | None:
    """Returns the seconds until end on the monotonic clock, or None for no end."""
    return None if end is None else max(end - time.monotonic(), 0)


class _WSStreamerCodec(WSCodec):
    @override
    def encode(self, data: BaseModel) -> bytes:
        return self.lower_perf_codec.encode(data)

    @override
    def decode(self, data: bytes, pld_t: type[P]) -> P:
        if data[0] == LOW_PERF_SPECIAL_CHAR:
            return self.lower_perf_codec.decode(data[1:], pld_t)
        frame = self.codec.decode(data, offset=1)
        return pld_t(type="data", payload=_Response(frame=frame))


_ENDPOINT = "/frame/stream"


class Streamer:
    """A streamer is used to stream frames of telemetry in real-time from a Synnax
    cluster. It should not be constructed directly, and should instead be created using
    the client's `open_streamer` method.

    To open a streamer, use the `open_streamer` method on the client and pass in the
    list of channels you'd like to stream. Once a new streamer has been opened, you
    can call the `read` method to read the next frame of telemetry. Once done, call
    the `close` method to close the streamer and free all necessary resources. We
    recommend using the streamer as a context manager to ensure that it is closed
    properly.

    Streamers also support the iterator protocol, allowing you to iterate over the
    frames of telemetry as they are received. This is useful when you want to process
    each frame as it is received.

    For detailed documentation, see
    https://docs.synnaxlabs.com/reference/client/stream-data
    """

    _stream: Stream[_Request, _Response]
    _adapter: ReadFrameAdapter
    # _dropped is True once a close gave up on the Core and dropped the connection.
    _dropped: bool

    def __init__(
        self,
        *,
        client: StreamClient,
        adapter: ReadFrameAdapter,
        downsample_factor: int = 1,
        throttle_rate: float = 0,
        exclude_groups: list[int] | None = None,
        on_missed: Callable[[], None] | None = None,
    ) -> None:
        validate_downsample_factor(downsample_factor)
        self._on_missed = on_missed
        self._adapter = adapter
        self._dropped = False
        client = client.with_codec(_WSStreamerCodec(self._adapter.codec))
        self._stream = client.stream(_ENDPOINT, _Request, _Response)
        self._request = partial(
            _Request,
            downsample_factor=downsample_factor,
            throttle_rate=throttle_rate,
            exclude_groups=exclude_groups or [],
        )
        self._stream.send(
            self._request(
                keys=self._adapter.keys,
                missed_requested=True,
                units=self._adapter.take_units(),
            )
        )
        try:
            self._adapter.fix_units(self._stream.receive().units)
        except BaseException:
            self._stream.close()
            raise

    @overload
    def read(self, *, timeout: CrudeTimeSpan) -> Frame | None:
        """Reads the next frame of telemetry from the streamer, or returns None when no
        frame arrives within the timeout.

        :param timeout: The maximum amount of time to wait for a frame to be received
        before returning None. This can be a float or integer representing the number
        of seconds, or a synnax TimeSpan object.
        :returns: The next frame of telemetry, or None if no frame is received within
            the timeout.
        """

    @overload
    def read(self) -> Frame:
        """Reads the next frame of telemetry from the streamer, blocking until a frame
        arrives.
        """

    @deprecate_positional("timeout")
    def read(self, *, timeout: CrudeTimeSpan | None = None) -> Frame | None:
        """Reads the next frame of telemetry from the streamer.

        :param timeout: The maximum amount of time to wait for a frame before returning
        None. With no timeout, the read blocks until a frame arrives.
        :returns: The next frame of telemetry, or None if no frame is received within
            the timeout.
        :raises Unreachable: If the link stalls past the client's keep-alive timeout.
        """
        seconds = TimeSpan.to_seconds(timeout)
        end = None if seconds is None else time.monotonic() + seconds
        while True:
            remaining = None if end is None else max(end - time.monotonic(), 0)
            try:
                res = self._stream.receive(timeout=remaining)
            except TimeoutError:
                return None
            if res.missed:
                _report_missed(self._on_missed)
            elif res.ack:
                self._adapter.fix_units(res.units)
            else:
                return self._adapter.adapt(Frame(res.frame))

    def update(self, channels: channel.Params) -> None:
        """Replaces the list of channels to stream with the new list.

        :param channels: The list of channels to stream.
        :raises NotFoundError: If any of the channels in the list are not found.
        """
        self._adapter.update(channels)
        units = self._adapter.take_units()
        self._stream.send(
            self._request(
                keys=self._adapter.keys, units=units, ack_requested=units is not None
            )
        )

    @deprecate_positional("timeout")
    def close(self, *, timeout: CrudeTimeSpan | None = None) -> None:
        """Closes the streamer and frees all network resources.

        :param timeout: The maximum amount of time to wait for the server to acknowledge
        the closure before raising a TimeoutError, as a number of seconds or a synnax
        TimeSpan. With no timeout, the close blocks until the server acknowledges it.
        """
        if self._dropped:
            return
        try:
            self._stream.close_send()
            while True:
                try:
                    self._stream.receive(timeout=TimeSpan.to_seconds(timeout))
                except EOF:
                    return
        except BaseException:
            self._dropped = True
            self._stream.close()
            raise

    def __iter__(self) -> Streamer:
        """Returns an iterator object that can be used to iterate over the frames of
        telemetry as they are received. This is useful when you want to process each
        frame as it is received.
        """
        return self

    def __enter__(self) -> Streamer:
        """Returns the streamer object when used as a context manager."""
        return self

    def __next__(self) -> Frame:
        """Reads the next frame of telemetry from the streamer. The loop ends when the
        stream closes, and raises any other error.
        """
        try:
            return self.read()
        except EOF:
            raise StopIteration from None

    def __exit__(self, *_: object) -> None:
        self.close()


class AsyncStreamer:
    """An asynchronous version of the Streamer class. This class is used to stream
    frames of telemetry in real-time from a Synnax cluster. It should not be constructed
    directly, and should instead be created using the client's `open_async_streamer`
    method.

    To open an async streamer, use the `open_async_streamer` method on the client and
    pass in the list of channels you'd like to stream. Once a new async streamer has
    been opened, you can call the `read` method to read the next frame of telemetry.
    Once done, call the `close` method to close the streamer and free all necessary
    resources. We recommend using the async streamer as an async context manager to
    ensure that it is closed properly.

    Async streamers also support the async iterator protocol, allowing you to iterate
    over the frames of telemetry as they are received. This is useful when you want to
    process each frame as it is received.
    """

    _stream: AsyncStream[_Request, _Response]
    _client: AsyncStreamClient
    _adapter: ReadFrameAdapter
    _update_lock: asyncio.Lock
    # _reading is held by the one task that reads the stream: a read or the close.
    _reading: asyncio.Lock
    # _dropped is True once a close gave up on the Core and dropped the connection.
    _dropped: bool

    def __init__(
        self,
        *,
        client: AsyncStreamClient,
        adapter: ReadFrameAdapter,
        downsample_factor: int,
        throttle_rate: float = 0,
        exclude_groups: list[int] | None = None,
        on_missed: Callable[[], None] | None = None,
    ) -> None:
        validate_downsample_factor(downsample_factor)
        self._on_missed = on_missed
        self._client = client
        self._adapter = adapter
        self._update_lock = asyncio.Lock()
        self._reading = asyncio.Lock()
        self._dropped = False
        self._request = partial(
            _Request,
            downsample_factor=downsample_factor,
            throttle_rate=throttle_rate,
            exclude_groups=exclude_groups or [],
        )

    async def _open(self) -> None:
        client = self._client.with_codec(_WSStreamerCodec(self._adapter.codec))
        self._stream = await client.stream(_ENDPOINT, _Request, _Response)
        async with drop_on_failure(self._stream):
            await self._stream.send(
                self._request(
                    keys=self._adapter.keys,
                    missed_requested=True,
                    units=self._adapter.take_units(),
                )
            )
            self._adapter.fix_units((await self._stream.receive()).units)

    @overload
    def read(self, *, timeout: CrudeTimeSpan) -> Coroutine[Any, Any, Frame | None]:
        """Reads the next frame of telemetry from the streamer, or returns None when no
        frame arrives within the timeout. A read that times out loses no frame.

        :param timeout: The maximum amount of time to wait for a frame before returning
            None, as a number of seconds or a synnax TimeSpan.
        :returns: The next frame of telemetry, or None if no frame is received within
            the timeout.
        """

    @overload
    def read(self) -> Coroutine[Any, Any, Frame]:
        """Reads the next frame of telemetry from the streamer, waiting until a frame
        arrives.
        """

    def read(
        self, *, timeout: CrudeTimeSpan | None = None
    ) -> Coroutine[Any, Any, Frame | None]:
        """Reads the next frame of telemetry from the streamer.

        :param timeout: The maximum amount of time to wait for a frame before returning
            None. With no timeout, the read waits until a frame arrives.
        :returns: The next frame of telemetry, or None if no frame is received within
            the timeout.
        :raises Unreachable: If the link stalls past the client's keep-alive timeout.
        """
        return self._read(TimeSpan.to_seconds(timeout))

    async def _read(self, seconds: float | None) -> Frame | None:
        end = None if seconds is None else time.monotonic() + seconds
        while True:
            try:
                async with asyncio.timeout(_until(end)):
                    await self._reading.acquire()
                try:
                    res = await self._stream.receive(timeout=_until(end))
                finally:
                    self._reading.release()
            except TimeoutError:
                return None
            except Exception as e:
                if self._dropped:
                    raise EOF from e
                raise
            if res.missed:
                _report_missed(self._on_missed)
            elif res.ack:
                self._adapter.fix_units(res.units)
            else:
                fr = Frame(res.frame)
                if not self._adapter.knows_units(fr):
                    await asyncio.to_thread(self._adapter.learn_units, fr)
                return self._adapter.adapt(fr)

    async def update(self, channels: channel.Params) -> None:
        """Replaces the list of channels to stream with the new list.

        :param channels: The list of channels to stream.
        :raises NotFoundError: If any of the channels in the list are not found.
        """
        # Overlapping updates take effect in call order.
        async with self._update_lock:
            # The retrieve is a blocking request, so it runs off the event loop. The
            # apply runs on it, so that a concurrent read never sees half an update.
            found = await asyncio.to_thread(self._adapter.retrieve, channels)
            self._adapter.apply(found)
            units = self._adapter.take_units()
            await self._stream.send(
                self._request(
                    keys=self._adapter.keys,
                    units=units,
                    ack_requested=units is not None,
                )
            )

    async def close_loop(self) -> None:
        """Closes the sending end of the streamer, requiring the caller to process all
        remaining frames and close acknowledgments by calling read, as when the
        streamer runs in a separate event loop or thread.
        """
        await self._stream.close_send()

    def close(
        self, *, timeout: CrudeTimeSpan | None = None
    ) -> Coroutine[Any, Any, None]:
        """Closes the streamer and frees all network resources, also when the close
        raises or is canceled. It is safe to close while another task waits in a read:
        the read raises EOF, and an async for loop ends.

        :param timeout: The maximum amount of time to wait for the server to acknowledge
            the closure before raising a TimeoutError, as a number of seconds or a
            synnax TimeSpan. With no timeout, the close waits until the server
            acknowledges it.
        """
        return self._close(TimeSpan.to_seconds(timeout))

    async def _close(self, seconds: float | None) -> None:
        try:
            async with asyncio.timeout(seconds):
                await drain(self._stream, self._reading)
        except (TimeoutError, asyncio.CancelledError):
            self._dropped = True
            await drop(self._stream)
            raise
        except Exception:
            # The connection that another close dropped has nothing left to close.
            if not self._dropped:
                raise
        finally:
            await self._stream.close()

    async def __aenter__(self) -> AsyncStreamer:
        """Returns the async streamer object when used as an async context manager."""
        return self

    def __aiter__(self) -> AsyncStreamer:
        """Returns an async iterator object that can be used to iterate over the frames
        of telemetry as they are received. This is useful when you want to process each
        frame as it is received.
        """
        return self

    async def __anext__(self) -> Frame:
        """Reads the next frame of telemetry from the streamer."""
        try:
            return await self.read()
        except EOF:
            raise StopAsyncIteration from None

    async def __aexit__(self, *_: object) -> None:
        """Closes the streamer when used as an async context manager"""
        await self.close()
