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
from collections.abc import AsyncGenerator
from contextlib import suppress
from enum import Enum
from typing import override

from pydantic import BaseModel

import synnax.channel.payload as channel
from alamos import NOOP, Instrumentation
from freighter import (
    EOF,
    AsyncStream,
    AsyncStreamClient,
    ExceptionPayload,
    Stream,
    StreamClient,
    StreamClosed,
)
from freighter.transport import P
from synnax.framer.adapter import ReadFrameAdapter, scope_alignments
from synnax.framer.codec import LOW_PERF_SPECIAL_CHAR, WSCodec
from synnax.framer.frame import Frame, FramePayload
from synnax.telem import CrudeTimestamp, Reduction, TimeRange, TimeSpan, Timestamp

AUTO_SPAN = TimeSpan(-1)

_ENDPOINT = "/frame/iterate"


class _Command(int, Enum):
    OPEN = 0
    NEXT = 1
    PREV = 2
    SEEK_FIRST = 3
    SEEK_LAST = 4
    SEEK_LE = 5
    SEEK_GE = 6
    VALID = 7
    ERROR = 8
    SEEK_KEYFRAME = 10


class _ResponseVariant(int, Enum):
    NONE = 0
    ACK = 1
    DATA = 2


class _Request(BaseModel):
    command: _Command
    span: TimeSpan | None = None
    bounds: TimeRange | None = None
    stamp: Timestamp | None = None
    keys: list[channel.Key] | None = None
    untimed_keys: list[channel.Key] | None = None
    chunk_size: int | None = None
    reduction: Reduction | None = None
    contiguous: bool | None = None


class _Response(BaseModel):
    variant: _ResponseVariant
    command: _Command
    ack: bool
    error: ExceptionPayload | None
    frame: FramePayload


class _WSIteratorCodec(WSCodec):
    @override
    def encode(self, data: BaseModel) -> bytes:
        return self.lower_perf_codec.encode(data)

    @override
    def decode(self, data: bytes, pld_t: type[P]) -> P:
        if data[0] == LOW_PERF_SPECIAL_CHAR:
            return self.lower_perf_codec.decode(data[1:], pld_t)
        frame = self.codec.decode(data, offset=1)
        return pld_t(
            type="data",
            payload=_Response(
                variant=_ResponseVariant.DATA,
                command=_Command(0),
                ack=False,
                error=None,
                frame=frame,
            ),
        )


def _open_request(
    *,
    tr: TimeRange,
    adapter: ReadFrameAdapter,
    chunk_size: int,
    reduction: Reduction | None,
    untimed: bool = False,
) -> _Request:
    return _Request(
        command=_Command.OPEN,
        bounds=tr,
        keys=adapter.keys,
        untimed_keys=adapter.keys if untimed else None,
        chunk_size=chunk_size,
        reduction=reduction,
        contiguous=True,
    )


def _adapt(adapter: ReadFrameAdapter, res: _Response) -> Frame:
    scope_alignments(res.frame.series)
    return adapter.adapt(Frame(channels=res.frame.keys, series=res.frame.series))


class Iterator:
    """Used to iterate over a databases telemetry in time-order. Do not instantiate it
    directly. Use the open_iterator method of the framer Client instead.

    Using an iterator is ideal when querying/processing large ranges of data, but is
    relatively complex and difficult to use. If you're looking to retrieve telemetry
    between two timestamps, see the framer Client read method instead.
    """

    _stream: Stream[_Request, _Response]
    _adapter: ReadFrameAdapter

    open: bool
    tr: TimeRange
    instrumentation: Instrumentation
    # value is the frame that the last call read. The alignments of a calculated channel
    # compare only inside one frame.
    value: Frame
    _chunk_size: int
    _reduction: Reduction | None
    _untimed: bool

    def __init__(
        self,
        *,
        tr: TimeRange,
        client: StreamClient,
        adapter: ReadFrameAdapter,
        chunk_size: int = 100000,
        reduction: Reduction | None = None,
        instrumentation: Instrumentation = NOOP,
        untimed: bool = False,
    ) -> None:
        self.tr = tr
        self.instrumentation = instrumentation
        self._adapter = adapter
        client = client.with_codec(_WSIteratorCodec(self._adapter.codec))
        self._stream = client.stream(_ENDPOINT, _Request, _Response)
        self._chunk_size = chunk_size
        self._reduction = reduction
        self._untimed = untimed
        self._open()

    def _open(self) -> None:
        """Opens the iterator, configuring it to iterate over the telemetry in the
        adapter's channels within the iterator's time range.
        """
        self._exec(
            _open_request(
                tr=self.tr,
                adapter=self._adapter,
                chunk_size=self._chunk_size,
                reduction=self._reduction,
                untimed=self._untimed,
            )
        )
        self.value = Frame()

    def next(self, span: TimeSpan) -> bool:
        """Reads the next time span of telemetry for each channel in the iterator.

        :param span: The span of time to read. A negative span is equivalent to calling
        prev with the absolute value of the span. If AUTO_SPAN is provided, the iterator
        will automatically determine the span of time to read. This is useful for
        iterating quickly over an entire time range.

        :returns: False if a segment satisfying the request can't be found for a
        particular channel or the iterator has accumulated an error.
        """
        return self._exec(_Request(command=_Command.NEXT, span=span))

    def prev(self, span: TimeSpan) -> bool:
        """Reads the previous time span of telemetry for each channel in the iterator.

        :param span: The span of time to read. A negative span is equivalent to calling
        next with the absolute value of the span. If AUTO_SPAN is provided, the iterator
        will automatically determine the span of time to read. This is useful for
        iterating quickly over an entire time range.

        :returns: False if a segment satisfying the request can't be found for a
        particular channel or the iterator has accumulated an error.
        """
        return self._exec(_Request(command=_Command.PREV, span=span))

    def seek_first(self) -> bool:
        """Seeks the iterator to the first segment in the time range, but does not read
        it. Also invalidates the iterator. The iterator will not be considered valid
        until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return self._exec(_Request(command=_Command.SEEK_FIRST))

    def seek_last(self) -> bool:
        """Seeks the iterator to the last segment in the time range, but does not read
        it. Also invalidates the iterator. The iterator will not be considered valid
        until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return self._exec(_Request(command=_Command.SEEK_LAST))

    def seek_le(self, stamp: Timestamp) -> bool:
        """Seeks the iterator to the first segment whose start is less than or equal to
        the provided timestamp. Also invalidates the iterator. The iterator will not be
        considered valid until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return self._exec(_Request(command=_Command.SEEK_LE, stamp=stamp))

    def seek_ge(self, stamp: Timestamp) -> bool:
        """Seeks the iterator to the first segment whose start is greater than or equal
        to the provided timestamp. Also invalidates the iterator. The iterator will not
        be considered valid until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return self._exec(_Request(command=_Command.SEEK_GE, stamp=stamp))

    def seek_keyframe(self, stamp: CrudeTimestamp) -> bool:
        """Seeks each channel to its last video keyframe at or before the provided
        timestamp, so that a call to next reads frames that decode up to it. Also
        invalidates the iterator. The iterator will not be considered valid until a
        call to next or prev. Open the iterator on video channels only: close raises the
        error of any other channel, an index included, unless another seek clears it.

        :param stamp: The time to show a frame of.
        :returns: False if no channel holds such a keyframe with every frame from it to
        the timestamp.
        """
        return self._exec(
            _Request(command=_Command.SEEK_KEYFRAME, stamp=Timestamp(stamp))
        )

    def valid(self) -> bool:
        """Returns true if the iterator value contains a valid segment, and False
        otherwise. valid most commonly returns false when the iterator is exhausted or
        has accumulated an error.
        """
        return self._exec(_Request(command=_Command.VALID))

    def close(self) -> None:
        """Close closes the iterator. An iterator MUST be closed after use, and this
        method should probably be placed in a 'finally' block. If the iterator is not
        closed, it may leak resources and threads.

        :raises Exception: the error that stopped the iterator, if a read failed.
        """
        self._stream.close_send()
        while True:
            try:
                self._stream.receive()
            except EOF:
                break

    def __iter__(self) -> Iterator:
        self.seek_first()
        return self

    def __next__(self) -> Frame:
        if not self.next(AUTO_SPAN):
            raise StopIteration
        return self.value

    def __enter__(self) -> Iterator:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()

    def _exec(self, req: _Request) -> bool:
        self._stream.send(req)
        self.value = Frame()
        while True:
            r = self._stream.receive()
            if r.variant == _ResponseVariant.ACK:
                return r.ack
            self.value.append(_adapt(self._adapter, r))


class AsyncIterator:
    """An asynchronous version of the Iterator class. Do not instantiate it directly.
    Use the open_async_iterator method of the framer Client instead.

    Await each call before you make the next one. A canceled call, such as one in an
    asyncio.timeout that expires, can leave the iterator at an unknown position, so each
    later call raises a RuntimeError. Close the iterator and open a new one.

    Another task can close the iterator while a call waits. The waiting call gets its
    reply, or raises StreamClosed when the stream ends first. Each later call raises
    StreamClosed, and so does an async for loop, because its data is not complete.
    """

    _stream: AsyncStream[_Request, _Response]
    _client: AsyncStreamClient
    _adapter: ReadFrameAdapter
    _chunk_size: int
    _reduction: Reduction | None
    # _busy is True from the send of a command to its ack. A canceled command leaves it
    # True, because the next command would read the responses of the canceled one.
    _busy: bool
    _closed: bool
    # _dropped is True once the iterator dropped the connection with no handshake.
    _dropped: bool
    # _reading is held by the one task that reads the stream: a command or the close.
    _reading: asyncio.Lock

    tr: TimeRange
    # value is the frame that the last call read. The alignments of a calculated channel
    # compare only inside one frame.
    value: Frame

    def __init__(
        self,
        *,
        tr: TimeRange,
        client: AsyncStreamClient,
        adapter: ReadFrameAdapter,
        chunk_size: int = 100000,
        reduction: Reduction | None = None,
    ) -> None:
        self.tr = tr
        self.value = Frame()
        self._client = client
        self._adapter = adapter
        self._chunk_size = chunk_size
        self._reduction = reduction
        self._busy = False
        self._closed = False
        self._dropped = False
        self._reading = asyncio.Lock()

    async def _open(self) -> None:
        client = self._client.with_codec(_WSIteratorCodec(self._adapter.codec))
        self._stream = await client.stream(_ENDPOINT, _Request, _Response)
        try:
            await self._exec(
                _open_request(
                    tr=self.tr,
                    adapter=self._adapter,
                    chunk_size=self._chunk_size,
                    reduction=self._reduction,
                )
            )
        except asyncio.CancelledError:
            await self._drop()
            raise
        except BaseException:
            await self._stream.close()
            raise

    async def next(self, span: TimeSpan) -> bool:
        """Reads the next time span of telemetry for each channel in the iterator.

        :param span: The span of time to read. A negative span is equivalent to calling
        prev with the absolute value of the span. If AUTO_SPAN is provided, the iterator
        will automatically determine the span of time to read. This is useful for
        iterating quickly over an entire time range.

        :returns: False if a segment satisfying the request can't be found for a
        particular channel or the iterator has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.NEXT, span=span))

    async def prev(self, span: TimeSpan) -> bool:
        """Reads the previous time span of telemetry for each channel in the iterator.

        :param span: The span of time to read. A negative span is equivalent to calling
        next with the absolute value of the span. If AUTO_SPAN is provided, the iterator
        will automatically determine the span of time to read. This is useful for
        iterating quickly over an entire time range.

        :returns: False if a segment satisfying the request can't be found for a
        particular channel or the iterator has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.PREV, span=span))

    async def seek_first(self) -> bool:
        """Seeks the iterator to the first segment in the time range, but does not read
        it. Also invalidates the iterator. The iterator will not be considered valid
        until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.SEEK_FIRST))

    async def seek_last(self) -> bool:
        """Seeks the iterator to the last segment in the time range, but does not read
        it. Also invalidates the iterator. The iterator will not be considered valid
        until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.SEEK_LAST))

    async def seek_le(self, stamp: Timestamp) -> bool:
        """Seeks the iterator to the first segment whose start is less than or equal to
        the provided timestamp. Also invalidates the iterator. The iterator will not be
        considered valid until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.SEEK_LE, stamp=stamp))

    async def seek_ge(self, stamp: Timestamp) -> bool:
        """Seeks the iterator to the first segment whose start is greater than or equal
        to the provided timestamp. Also invalidates the iterator. The iterator will not
        be considered valid until a call to next or prev.

        :returns: False if the iterator is not pointing to a valid segment for a
        particular channel or has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.SEEK_GE, stamp=stamp))

    async def seek_keyframe(self, stamp: CrudeTimestamp) -> bool:
        """Seeks each channel to its last video keyframe at or before the provided
        timestamp, so that a call to next reads frames that decode up to it. Also
        invalidates the iterator. The iterator will not be considered valid until a
        call to next or prev. Open the iterator on video channels only: close raises the
        error of any other channel, an index included, unless another seek clears it.

        :param stamp: The time to show a frame of.
        :returns: False if no channel holds such a keyframe with every frame from it to
        the timestamp.
        """
        return await self._exec(
            _Request(command=_Command.SEEK_KEYFRAME, stamp=Timestamp(stamp))
        )

    async def valid(self) -> bool:
        """Returns true if the iterator value contains a valid segment, and False
        otherwise. valid most commonly returns false when the iterator is exhausted or
        has accumulated an error.
        """
        return await self._exec(_Request(command=_Command.VALID))

    async def close(self) -> None:
        """Closes the iterator. An iterator MUST be closed after use, also after a
        canceled call. We recommend using the iterator as an async context manager to
        ensure that it is closed properly.

        It is safe to close while another task waits in a call: the close waits until
        that call ends. The connection is always freed, also when the close raises. A
        canceled close drops the connection at once, and does not wait for the Core.

        :raises Exception: the error that stopped the iterator, if a read failed.
        """
        self._closed = True
        try:
            await self._stream.close_send()
            async with self._reading:
                while True:
                    await self._stream.receive()
        except EOF:
            pass
        except asyncio.CancelledError:
            await self._drop()
            raise
        except Exception:
            # The connection that another close dropped has nothing left to close.
            if not self._dropped:
                raise
        finally:
            await self._stream.close()

    async def _drop(self) -> None:
        # The caller stopped waiting, so this skips the wait for the closing handshake,
        # which a Core that does not answer makes long.
        self._dropped = True
        with suppress(TimeoutError):
            async with asyncio.timeout(0):
                await self._stream.close()

    async def __aiter__(self) -> AsyncGenerator[Frame]:
        """Reads the whole time range from its start, one chunk at a time."""
        await self.seek_first()
        while await self.next(AUTO_SPAN):
            yield self.value

    async def __anext__(self) -> Frame:
        if not await self.next(AUTO_SPAN):
            raise StopAsyncIteration
        return self.value

    async def __aenter__(self) -> AsyncIterator:
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.close()

    async def _exec(self, req: _Request) -> bool:
        self._check_open()
        if self._busy:
            raise RuntimeError(
                "another call on this iterator has not finished: await each call "
                "before the next, and after a canceled call, close the iterator and "
                "open a new one"
            )
        self._busy = True
        try:
            async with self._reading:
                await self._stream.send(req)
                self.value = Frame()
                while True:
                    r = await self._stream.receive()
                    if r.variant == _ResponseVariant.ACK:
                        break
                    self.value.append(_adapt(self._adapter, r))
            await self._adapter.ask_clocks(self.value)
            self._busy = False
            return r.ack
        except Exception as e:
            self._busy = False
            if self._dropped or isinstance(e, EOF):
                self._check_open()
            raise

    def _check_open(self) -> None:
        if self._closed:
            raise StreamClosed
