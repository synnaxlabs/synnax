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
from collections.abc import Generator, Mapping
from contextlib import contextmanager, suppress
from enum import Enum
from typing import Literal, NoReturn, TypeAlias, overload, override
from uuid import uuid4

from pydantic import BaseModel, Field

import synnax.channel.payload as channel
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
from freighter.websocket import Message
from synnax.framer.adapter import WriteFrameAdapter
from synnax.framer.codec import (
    HIGH_PERF_SPECIAL_CHAR,
    LOW_PERF_SPECIAL_CHAR,
    WSCodec,
)
from synnax.framer.frame import CrudeFrame, FramePayload, K
from synnax.telem import CrudeSeries, CrudeTimestamp, TimeSpan, Timestamp
from x.control import Authority, CrudeAuthority
from x.exceptions import Error, Registry
from x.lists import normalize
from x.params import deprecate_positional

_ENDPOINT = "/frame/write"


class WriterCommand(int, Enum):
    OPEN = 0
    WRITE = 1
    COMMIT = 2
    SET_AUTHORITY = 3


class WriterMode(int, Enum):
    PERSIST_STREAM = 1
    PERSIST = 2
    STREAM = 3


CrudeWriterMode: TypeAlias = (
    WriterMode
    | Literal["persist_stream"]
    | Literal["persist"]
    | Literal["stream"]
    | int
)


class WriterSubject(BaseModel):
    """The control subject that a writer opens with. The Core names a subject that has
    no name after the user or API key that the client logged in with."""

    key: str
    name: str = ""
    group: int = 0


class WriterConfig(BaseModel):
    authorities: list[int] = [Authority.ABSOLUTE]
    control_subject: WriterSubject | None = None
    start: Timestamp | None = None
    keys: list[channel.Key]
    mode: WriterMode = WriterMode.PERSIST_STREAM
    err_on_unauthorized: bool = False
    enable_auto_commit: bool = True
    auto_index_persist_interval: TimeSpan = TimeSpan.SECOND
    time_groups: list[list[channel.Key]] | None = None
    arrival_timed: bool = False
    time_of: channel.Key | None = None


class WriterRequest(BaseModel):
    config: WriterConfig | None = None
    command: WriterCommand
    frame: FramePayload | None = None


class MovedSamples(BaseModel):
    """Counts the samples of a channel that the Core stored later than their
    timestamps. A writer that takes a channel over from another writer, and whose clock
    is behind the last sample of that writer, gets each sample stored at the next free
    nanosecond after it, until its timestamps pass that sample."""

    key: channel.Key
    """The key of the channel."""
    count: int
    """The number of moved samples."""
    largest: TimeSpan
    """The largest move of one of them."""


class WriterResponse(BaseModel):
    command: WriterCommand
    end: Timestamp
    err: ExceptionPayload
    authorized: bool
    # The keys that the time of the channels is under, in the reply to an open.
    clocks: list[channel.Key] | None = None
    # The samples that the Core moved, in the reply to a commit.
    moved: list[MovedSamples] | None = None


class CommitResult(BaseModel):
    """The result of a commit."""

    end: Timestamp
    """The end of the committed time range. Zero if the commit lacked control or if the
    writer writes only virtual channels."""
    authorized: bool
    """False if the writer lacked control of a channel with samples to commit, or if
    the Core refused a write since the last commit. Each refused write is reported at
    one commit only. The writer stays open so that it can regain control."""
    moved: list[MovedSamples] = Field(default_factory=list)
    """The samples of each channel that the Core stored later than their timestamps.
    Each moved sample is reported at one commit only."""


class _WSWriterCodec(WSCodec):
    @override
    def encode(self, data: BaseModel) -> bytes:
        if not isinstance(data, Message):
            raise TypeError(f"expected Message, got {type(data)}")
        if (
            data.type == "close"
            or data.payload is None
            or data.payload.command != WriterCommand.WRITE
        ):
            return bytes([LOW_PERF_SPECIAL_CHAR]) + self.lower_perf_codec.encode(data)
        encoded = self.codec.encode(data.payload.frame, start_offset=1)
        buf = bytearray(encoded)
        buf[0] = HIGH_PERF_SPECIAL_CHAR
        return bytes(buf)

    @override
    def decode(self, data: bytes, pld_t: type[P]) -> P:
        if data[0] != LOW_PERF_SPECIAL_CHAR:
            raise ValueError(
                "received a high-performance data frame on the writer response stream"
            )
        return self.lower_perf_codec.decode(data[1:], pld_t)


def _parse_writer_mode(mode: CrudeWriterMode) -> WriterMode:
    if mode == "persist_stream":
        return WriterMode.PERSIST_STREAM
    if mode == "persist":
        return WriterMode.PERSIST
    if mode == "stream":
        return WriterMode.STREAM
    if isinstance(mode, WriterMode):
        return mode
    if isinstance(mode, int):
        try:
            return WriterMode(mode)
        except ValueError:
            pass
    raise ValueError(f"invalid writer mode {mode}")


class WriterClosed(Error): ...


def open_config(
    *,
    adapter: WriteFrameAdapter,
    start: CrudeTimestamp | None,
    name: str,
    group: int,
    authorities: CrudeAuthority | list[CrudeAuthority],
    mode: CrudeWriterMode,
    err_on_unauthorized: bool,
    enable_auto_commit: bool,
    auto_index_persist_interval: TimeSpan,
    arrival_timed: bool,
) -> WriterConfig:
    """Returns the config that opens a writer on the channels of adapter, under a new
    control subject.
    """
    return WriterConfig(
        control_subject=WriterSubject(name=name, key=str(uuid4()), group=group),
        keys=adapter.keys,
        start=None if start is None else Timestamp(start),
        authorities=normalize(authorities),
        mode=_parse_writer_mode(mode),
        err_on_unauthorized=err_on_unauthorized,
        enable_auto_commit=enable_auto_commit,
        auto_index_persist_interval=auto_index_persist_interval,
        time_groups=adapter.time_groups,
        arrival_timed=arrival_timed,
        time_of=adapter.time_of,
    )


def _authority_request(
    adapter: WriteFrameAdapter,
    value: (
        dict[channel.Key | str | channel.Payload, CrudeAuthority]
        | channel.Key
        | str
        | CrudeAuthority
    ),
    authority: CrudeAuthority | None,
) -> WriterRequest:
    if isinstance(value, int) and authority is None:
        cfg = WriterConfig(keys=[], authorities=[value])
    else:
        auth_map: dict[channel.Key | str | channel.Payload, CrudeAuthority]
        if isinstance(value, (channel.Key, str)):
            if authority is None:
                raise ValueError(
                    "authority must be provided when setting a single channel"
                )
            auth_map = {value: authority}
        elif isinstance(value, dict):
            auth_map = value
        else:
            raise ValueError(f"unexpected authority value type: {type(value)}")
        resolved = adapter.adapt_dict_keys(auth_map)
        cfg = WriterConfig(
            keys=list(resolved.keys()),
            authorities=list(resolved.values()),
        )
    return WriterRequest(command=WriterCommand.SET_AUTHORITY, config=cfg)


class Writer:
    """A writer is used to write telemetry to a set of channels in time order. It
    should not be constructed directly, and should instead be created using the Synnax
    client's open_writer method.

    The writer is a streaming protocol that is heavily optimized for performance. This
    comes at the cost of increased complexity, and should only be used directly when
    writing large volumes of data (such as recording telemetry from a sensor or
    ingesting data from a file). Simpler methods (such as client.write()) should be
    used in most cases.

    For a detailed guide on writing data to Synnax, see
    https://docs.synnaxlabs.com/reference/client/write-data. A rough summary of the
    write process is detailed below:

    1. The writer is opened with a list of channel keys (or names). Each index starts
    at the first timestamp written to it, and a write fails if it overlaps existing
    telemetry. If the writer is opened successfully, the caller is then free to write
    frames to the writer.

    2. To write a frame, the caller can use the write method and follow the validation
    rules described in the method's documentation. This process is asynchronous, meaning
    that write will return before the frame has been written to the cluster. This also
    means that the writer can accumulate an error after write is called. If the writer
    accumulates an error, subsequent calls to `write` will repeatedly throw that error.
    If write throws an error, the writer can no longer be used, and it must be closed
    and re-opened to continue writing.

    3. To commit the written frames to the database, the caller can call the commit
    method. Unlike write, commit is synchronous, meaning that it will not return until
    all frames have been committed to the database. If commit fails or the writer
    has accumulated an error through previous calls to commit or write, then commit
    will throw that error. If commit throws an error, the writer can no longer be used,
    and it must be closed and re-opened to continue writing. Commit can be called
    several times throughout a writer's lifetime, and will commit all frames written
    since the last commit.

    4. A writer MUST be closed after use in order to prevent resource leaks. Close
    should typically be called in a 'finally' block. If the writer has accumulated an
    error, close will raise the accumulated error.
    """

    _stream: Stream[WriterRequest, WriterResponse]
    _adapter: WriteFrameAdapter
    _registry: Registry
    _close_exc: Exception | None = None

    start: CrudeTimestamp | None

    def __init__(
        self,
        *,
        start: CrudeTimestamp | None,
        client: StreamClient,
        registry: Registry,
        adapter: WriteFrameAdapter,
        name: str = "",
        authorities: CrudeAuthority | list[CrudeAuthority] = Authority.ABSOLUTE,
        mode: CrudeWriterMode = WriterMode.PERSIST_STREAM,
        err_on_unauthorized: bool = False,
        enable_auto_commit: bool = True,
        auto_index_persist_interval: TimeSpan = TimeSpan.SECOND,
        arrival_timed: bool = False,
        group: int = 0,
    ) -> None:
        self.start = start
        self._adapter = adapter
        self._registry = registry
        client = client.with_codec(_WSWriterCodec(adapter.codec))
        self._stream = client.stream(_ENDPOINT, WriterRequest, WriterResponse)
        config = open_config(
            adapter=adapter,
            start=start,
            name=name,
            group=group,
            authorities=authorities,
            mode=mode,
            err_on_unauthorized=err_on_unauthorized,
            enable_auto_commit=enable_auto_commit,
            auto_index_persist_interval=auto_index_persist_interval,
            arrival_timed=arrival_timed,
        )
        self._stream.send(WriterRequest(command=WriterCommand.OPEN, config=config))
        adapter.set_clocks(self._stream.receive().clocks or [])

    @overload
    def write(
        self,
        channels_or_data: channel.Params,
        series: CrudeSeries | list[CrudeSeries],
    ) -> None: ...

    @overload
    def write(
        self,
        channels_or_data: CrudeFrame[K],
    ) -> None: ...

    @overload
    def write(
        self,
        channels_or_data: Mapping[channel.Key | str, CrudeSeries],
    ) -> None: ...

    def write(
        self,
        channels_or_data: channel.Params | CrudeFrame[K],
        series: CrudeSeries | list[CrudeSeries] | None = None,
    ) -> None:
        """Writes the given data to the database. The formats are listed below. Before
        we get into them, here are some important terms to know.

            1. Channel ID -> the key or name of the channel(s) you're writing to.
            2. Series or CrudeSeries -> the data for that channel, which can be
            represented as a synnax Series type, a numpy array, or a simple Python
            list. You can also provide a single numeric (or, in the case of variable
            length types, a string or JSON) value and Synnax will convert it into a
            Series for you.

        Here are the formats you can use to write data to a Synnax cluster:

            1. Channel ID and a single series: Writes the series for the given channel.
            2. A list of channel ids and their corresponding series: Assumes a
            one to one mapping of ids to series i.e. the channel id at index i
            corresponds to the series at index i.
            3. A Synnax Frame (see the Frame documentation for more).
            4. A dictionary of channel ids to series i.e. write the series for the
            given channel id.
            5. A pandas DataFrame where the columns are the channel ids and the rows
            are the series to write. A blank or NaN cell raises a ValueError, except a
            None for a JSON channel. To store NaN, use a dictionary.
            6. A dictionary of channel ids to a single
            numeric value. Synnax will convert this into a series for you.

        In each format, "time" holds the time of the samples. It goes to the index
        channel of each channel in the write, except an index channel that the write
        holds. When the writer opened on a channel named "time", "time" is that
        channel.

        There are a few important rules to keep in mind when writing data to a Synnax
        cluster:

            1. An index channel and each of its data channels have the same number of
            samples, and each channel of the writer that shares the index is in the
            write.
            2. The writer writes an index channel before or together with its data
            channels, unless arrival_timed is on. Then no write holds an index channel.
            3. The values of an index channel increase monotonically.

        :raises ValidationError: If "time" is the time of no channel in the write.
        :raises: If the writer has accumulated an error. Once write throws,
        all subsequent calls to write and/or commit will also fail. At this point,
        the writer must be closed and re-opened in order to continue writing.
        """
        if self._close_exc is not None:
            raise self._close_exc
        frame = self._adapter.adapt(channels_or_data, series)
        try:
            self._exec(
                WriterRequest(command=WriterCommand.WRITE, frame=frame.to_payload()),
                timeout=0,
            )
        except TimeoutError:
            ...

    @overload
    def set_authority(self, value: CrudeAuthority) -> None:
        """Sets the authority level for all channels the writer is writing to.

        :param value: The authority level to set (0-255). Use Authority.ABSOLUTE (255)
            for exclusive control or Authority.DEFAULT (1) for standard priority.
        """

    @overload
    def set_authority(
        self,
        value: channel.Key | str,
        *,
        authority: CrudeAuthority,
    ) -> None:
        """Sets the authority level for a single channel.

        :param value: The key or name of the channel to set authority for.
        :param authority: The authority level to set (0-255).
        """

    @overload
    def set_authority(
        self,
        value: dict[channel.Key | str | channel.Payload, CrudeAuthority],
    ) -> None:
        """Sets the authority level for multiple channels.

        :param value: A dictionary mapping channel keys/names to their authority levels.
        """

    @deprecate_positional("authority")
    def set_authority(
        self,
        value: (
            dict[channel.Key | str | channel.Payload, CrudeAuthority]
            | channel.Key
            | str
            | CrudeAuthority
        ),
        *,
        authority: CrudeAuthority | None = None,
    ) -> None:
        """Sets the control authority for channels the writer is writing to. Authority
        determines which writer takes precedence when multiple writers attempt to write
        to the same channel. Higher authority values take priority over lower ones.

        This method has three call signatures:

        1. Set authority for all channels:
            writer.set_authority(Authority.ABSOLUTE)

        2. Set authority for a single channel by key or name:
            writer.set_authority("my_channel", authority=Authority.ABSOLUTE)
            writer.set_authority(channel_key, authority=200)

        3. Set authority for multiple channels via dictionary:
            writer.set_authority({
                "channel_a": Authority.ABSOLUTE,
                "channel_b": 100,
            })

        Authority levels range from 0 to 255:
            - Authority.ABSOLUTE (255): Highest priority. No other writer can take
              control while this writer is active.
            - Authority.DEFAULT (1): Standard priority for normal operations.
            - Custom values (0-255): Higher values take precedence over lower ones.

        :param value: Either an authority level (int) to apply to all channels, a
            channel key/name to set authority for a single channel, or a dictionary
            mapping channels to their authority levels.
        :param authority: The authority level when setting for a single channel.
            Required when value is a channel key or name, ignored otherwise.
        :raises ValueError: If a single channel is specified without an authority value.
        :raises: Any accumulated error from previous writer operations.
        """
        if self._close_exc is not None:
            raise self._close_exc
        self._exec(_authority_request(self._adapter, value, authority))

    def commit(self) -> Timestamp:
        """Commits the written frames to the database, and returns once the Core
        answers.

        :returns: The end of the committed time range. Zero if the commit lacked control
            or the writer writes only virtual channels. Use commit_result to learn
            whether the Core refused data.
        :raises: An exception if the commit fails or any calls to previous writer
            methods have thrown an exception. Once commit fails, the writer must be
            closed and re-opened to continue use.
        """
        return self.commit_result().end

    def commit_result(self) -> CommitResult:
        """Commits like commit, and also reports whether the Core refused data.

        :returns: The result of the commit.
        :raises WriterClosed: If the writer was closed before the commit.
        :raises EOF: If the Core ends the stream during the commit.
        :raises ValidationError: If the Core rejects the commit.
        """
        if self._close_exc is not None:
            raise self._close_exc
        res = self._exec(WriterRequest(command=WriterCommand.COMMIT))
        return CommitResult(
            end=res.end, authorized=res.authorized, moved=res.moved or []
        )

    def close(self) -> None:
        """Closes the writer, raising any accumulated error encountered during
        operation. A writer MUST be closed after use, and this method should probably
        be placed in a 'finally' block.
        """
        if self._close_exc is not None:
            if isinstance(self._close_exc, WriterClosed):
                return
            raise self._close_exc
        self._stream.close_send()
        while True:
            if self._close_exc is not None:
                if isinstance(self._close_exc, WriterClosed):
                    return
                raise self._close_exc
            try:
                res = self._stream.receive()
            except EOF:
                self._close_exc = WriterClosed()
                continue
            except Exception as recv_exc:
                self._close_exc = recv_exc
                continue
            self._close_exc = self._registry.decode(res.err)

    def _exec(self, req: WriterRequest, timeout: int | None = None) -> WriterResponse:
        try:
            self._stream.send(req)
        except Exception as send_exc:
            self._fail(send_exc)
        while True:
            try:
                res = self._stream.receive(timeout=timeout)
            except TimeoutError:
                raise
            except Exception as recv_exc:
                self._fail(recv_exc)
            decoded_exc = self._registry.decode(res.err)
            if decoded_exc is not None:
                self._fail(decoded_exc)
            if res.command == req.command:
                return res

    def _fail(self, exc: Exception) -> NoReturn:
        self._close_exc = exc
        self._stream.close_send()
        raise exc

    def __enter__(self) -> Writer:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()


class AsyncWriter:
    """An asynchronous version of the Writer class. Do not instantiate it directly. Use
    the open_async_writer method of the framer Client instead.

    Await each call before you make the next one: a call made while another one runs
    raises a RuntimeError. A canceled write leaves the writer usable, but the Core may
    still receive its data. After a canceled commit, commit_result, or set_authority,
    such as one in an asyncio.timeout that expires, each later call raises a
    RuntimeError. Close the writer and open a new one.

    Another task can close the writer while a call waits. The waiting call gets its
    reply, or raises WriterClosed when the stream ends first. Each later call raises
    WriterClosed.
    """

    _client: AsyncStreamClient
    _stream: AsyncStream[WriterRequest, WriterResponse]
    _adapter: WriteFrameAdapter
    _registry: Registry
    _close_exc: Exception | None
    # _busy is True while a call runs. A canceled call that has a reply leaves it True,
    # because the next command would read the reply of the canceled one.
    _busy: bool
    _closed: bool
    # _reading is held by the one task that reads the stream: a command or the close.
    _reading: asyncio.Lock

    def __init__(
        self,
        *,
        client: AsyncStreamClient,
        adapter: WriteFrameAdapter,
        registry: Registry,
    ) -> None:
        self._client = client
        self._adapter = adapter
        self._registry = registry
        self._close_exc = None
        self._busy = False
        self._closed = False
        self._reading = asyncio.Lock()

    async def _open(self, config: WriterConfig) -> None:
        client = self._client.with_codec(_WSWriterCodec(self._adapter.codec))
        self._stream = await client.stream(_ENDPOINT, WriterRequest, WriterResponse)
        try:
            await self._stream.send(
                WriterRequest(command=WriterCommand.OPEN, config=config)
            )
            self._adapter.set_clocks((await self._stream.receive()).clocks or [])
        except BaseException:
            await self._drop()
            raise

    @overload
    async def write(
        self,
        channels_or_data: channel.Params,
        series: CrudeSeries | list[CrudeSeries],
    ) -> None: ...

    @overload
    async def write(
        self,
        channels_or_data: CrudeFrame[K],
    ) -> None: ...

    @overload
    async def write(
        self,
        channels_or_data: Mapping[channel.Key | str, CrudeSeries],
    ) -> None: ...

    async def write(
        self,
        channels_or_data: channel.Params | CrudeFrame[K],
        series: CrudeSeries | list[CrudeSeries] | None = None,
    ) -> None:
        """Writes the given data to the database. Takes the formats, and follows the
        rules, of Writer.write. Returns before the Core has written the data.

        :raises: If the writer has accumulated an error. Once write throws, all
            subsequent calls to write and/or commit will also fail. At this point, the
            writer must be closed and re-opened in order to continue writing.
        """
        with self._call(has_reply=False):
            if not self._adapter.is_cached(channels_or_data, is_write=True):
                await asyncio.to_thread(self._adapter.resolve, channels_or_data, series)
            # A conversion warning names the caller only when adapt runs here.
            frame = self._adapter.adapt(channels_or_data, series)
            with suppress(TimeoutError):
                await self._exec(
                    WriterRequest(
                        command=WriterCommand.WRITE, frame=frame.to_payload()
                    ),
                    0,
                )

    @overload
    async def set_authority(self, value: CrudeAuthority) -> None: ...

    @overload
    async def set_authority(
        self,
        value: channel.Key | str,
        *,
        authority: CrudeAuthority,
    ) -> None: ...

    @overload
    async def set_authority(
        self,
        value: dict[channel.Key | str | channel.Payload, CrudeAuthority],
    ) -> None: ...

    async def set_authority(
        self,
        value: (
            dict[channel.Key | str | channel.Payload, CrudeAuthority]
            | channel.Key
            | str
            | CrudeAuthority
        ),
        *,
        authority: CrudeAuthority | None = None,
    ) -> None:
        """Sets the control authority for channels the writer is writing to, with the
        call signatures of Writer.set_authority.

        :param value: Either an authority level (int) to apply to all channels, a
            channel key/name to set authority for a single channel, or a dictionary
            mapping channels to their authority levels.
        :param authority: The authority level when setting for a single channel.
            Required when value is a channel key or name, ignored otherwise.
        :raises ValueError: If a single channel is specified without an authority value.
        :raises: Any accumulated error from previous writer operations.
        """
        with self._call(has_reply=True):
            if isinstance(value, int) or self._adapter.is_cached(value):
                req = _authority_request(self._adapter, value, authority)
            else:
                req = await asyncio.to_thread(
                    _authority_request, self._adapter, value, authority
                )
            await self._exec(req)

    async def commit(self) -> Timestamp:
        """Commits the written frames to the database, and returns once the Core
        answers.

        :returns: The end of the committed time range. Zero if the commit lacked control
            or the writer writes only virtual channels. Use commit_result to learn
            whether the Core refused data.
        :raises: An exception if the commit fails or any calls to previous writer
            methods have thrown an exception. Once commit fails, the writer must be
            closed and re-opened to continue use.
        """
        return (await self.commit_result()).end

    async def commit_result(self) -> CommitResult:
        """Commits like commit, and also reports whether the Core refused data.

        :returns: The result of the commit.
        :raises WriterClosed: If the writer was closed before the commit.
        :raises EOF: If the Core ends the stream during the commit.
        :raises ValidationError: If the Core rejects the commit.
        """
        with self._call(has_reply=True):
            res = await self._exec(WriterRequest(command=WriterCommand.COMMIT))
        return CommitResult(
            end=res.end, authorized=res.authorized, moved=res.moved or []
        )

    async def close(self) -> None:
        """Closes the writer, raising any accumulated error encountered during
        operation. A writer MUST be closed after use, also after a canceled call. We
        recommend using the writer as an async context manager to ensure that it is
        closed properly.

        It is safe to close while another task waits in a call: the close waits until
        that call ends. The connection is always freed, also when the close raises or is
        canceled.
        """
        self._closed = True
        try:
            if self._close_exc is None:
                # A receive finds the error of a stream that the Core ended.
                with suppress(EOF):
                    await self._stream.close_send()
            async with self._reading:
                while self._close_exc is None:
                    exc: Exception | None
                    try:
                        exc = self._registry.decode((await self._stream.receive()).err)
                    except EOF:
                        exc = WriterClosed()
                    except Exception as recv_exc:
                        exc = recv_exc
                    # A canceled close in another task sets it and drops the connection.
                    if self._close_exc is None:
                        self._close_exc = exc
        except asyncio.CancelledError:
            if self._close_exc is None:
                self._close_exc = WriterClosed()
            await self._drop()
            raise
        finally:
            if self._close_exc is None:
                self._close_exc = WriterClosed()
            await self._stream.close()
        if not isinstance(self._close_exc, WriterClosed):
            raise self._close_exc

    async def _drop(self) -> None:
        # Skips the wait for the closing handshake, which a Core that does not answer
        # makes long.
        with suppress(TimeoutError):
            async with asyncio.timeout(0):
                await self._stream.close()

    def _check_open(self) -> None:
        if self._close_exc is not None:
            raise self._close_exc
        if self._closed:
            raise WriterClosed

    @contextmanager
    def _call(self, *, has_reply: bool) -> Generator[None]:
        self._check_open()
        if self._busy:
            raise RuntimeError(
                "another call on this writer has not finished: await each call before "
                "the next, and after a canceled commit or set_authority, close the "
                "writer and open a new one"
            )
        self._busy = True
        try:
            yield
        except asyncio.CancelledError:
            self._busy = has_reply
            raise
        except Exception:
            self._busy = False
            raise
        self._busy = False

    async def _exec(
        self, req: WriterRequest, wait: float | None = None
    ) -> WriterResponse:
        async with self._reading:
            # The writer can close while the call retrieves a channel.
            self._check_open()
            try:
                await self._stream.send(req)
            except Exception as send_exc:
                await self._fail(send_exc)
            while True:
                try:
                    res = await self._stream.receive(timeout=wait)
                except TimeoutError:
                    raise
                except Exception as recv_exc:
                    await self._fail(recv_exc)
                decoded_exc = self._registry.decode(res.err)
                if decoded_exc is not None:
                    await self._fail(decoded_exc)
                if res.command == req.command:
                    return res

    async def _fail(self, exc: Exception) -> NoReturn:
        # A canceled close drops the connection under the call that it waited for.
        if isinstance(self._close_exc, WriterClosed):
            raise self._close_exc
        if self._closed and isinstance(exc, (EOF, StreamClosed)):
            exc = WriterClosed()
        self._close_exc = exc
        await self._stream.close_send()
        raise exc

    async def __aenter__(self) -> AsyncWriter:
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.close()
