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
from collections.abc import AsyncGenerator, Sequence
from contextlib import asynccontextmanager, suppress
from typing import Any

from websockets.asyncio.server import ServerConnection, serve
from websockets.exceptions import ConnectionClosed

from freighter import URL, AsyncWebsocketClient, UnaryClient, WebsocketClient
from synnax.exceptions import create_registry
from synnax.framer.client import Client
from synnax.framer.codec import (
    HIGH_PERF_SPECIAL_CHAR,
    LOW_PERF_SPECIAL_CHAR,
    Codec,
)
from synnax.framer.frame import Frame
from tests.framer import SlowUnaryClient, framer_client
from x.codec import JSONCodec
from x.telem import DataType


class FakeCore:
    """Plays the Core for the one stream that a spec opens on it. It shares the event
    loop of the spec, so it cannot answer a call that blocks. Its frames hold samples of
    the float64 channels in keys.
    """

    def __init__(self, keys: Sequence[int] = (1,)) -> None:
        self.requests: list[dict[str, Any]] = []
        """The JSON requests of the stream."""
        self.opened = asyncio.Event()
        """Set at the first request."""
        self.closed = asyncio.Event()
        """Set when the connection has ended."""
        self._codec = Codec()
        self._codec.update(keys=list(keys), data_types=[DataType.FLOAT64] * len(keys))
        self._ws: ServerConnection | None = None
        self._running = asyncio.Event()
        self._running.set()

    async def answer(self, request: dict[str, Any]) -> None:
        """Answers a JSON request."""
        raise NotImplementedError

    async def answer_frame(self, frame: Frame) -> None:
        """Answers a frame."""
        raise NotImplementedError

    def end(self) -> dict[str, Any]:
        """Returns the payload that opens and closes the stream."""
        raise NotImplementedError

    async def close(self, error: dict[str, Any] | None = None) -> None:
        """Closes the stream, with error unless it is None."""
        await self.send(self.end(), type_="close", error=error)

    async def send(
        self,
        payload: dict[str, Any],
        *,
        type_: str = "data",
        error: dict[str, Any] | None = None,
    ) -> None:
        await self._running.wait()
        msg = json.dumps({"type": type_, "payload": payload, "error": error}).encode()
        await self._connection.send(bytes([LOW_PERF_SPECIAL_CHAR]) + msg)

    async def send_frame(self, frame: Frame) -> None:
        await self._running.wait()
        data = bytearray(self._codec.encode(frame, start_offset=1))
        data[0] = HIGH_PERF_SPECIAL_CHAR
        await self._connection.send(bytes(data))

    def stall(self) -> None:
        """Stops each read, each answer, and the closing handshake, as a Core that hangs
        does."""
        self._running.clear()
        self._connection.transport.pause_reading()

    def resume(self) -> None:
        self._running.set()
        self._connection.transport.resume_reading()

    async def handle(self, ws: ServerConnection) -> None:
        self._ws = ws
        # A client that drops the connection fails the next send.
        with suppress(ConnectionClosed):
            await self._serve(ws)
        await ws.wait_closed()
        self.closed.set()

    async def _serve(self, ws: ServerConnection) -> None:
        await self.send(self.end(), type_="open")
        async for msg in ws:
            if msg[0] == HIGH_PERF_SPECIAL_CHAR:
                assert isinstance(msg, bytes)
                await self.answer_frame(Frame(self._codec.decode(msg, offset=1)))
                continue
            request = json.loads(msg[1:] if msg[0] == LOW_PERF_SPECIAL_CHAR else msg)
            if request["type"] == "close":
                await self.send(self.end(), type_="close")
                break
            self.requests.append(request["payload"])
            self.opened.set()
            await self.answer(request["payload"])

    @property
    def _connection(self) -> ServerConnection:
        assert self._ws is not None
        return self._ws


async def end_open(
    core: FakeCore,
    opening: asyncio.Task[Any],
    *,
    invalid: bool = False,
    hangs: bool = True,
) -> None:
    """Ends opening once it reaches core: answers it with a payload that is not valid
    when invalid, else cancels it. Checks that it ends at once, even when hangs makes
    the Core hang, and that the connection closes.
    """
    async with asyncio.timeout(5):
        await core.opened.wait()
    if invalid:
        await core.send({})
    if hangs:
        core.stall()
    if not invalid:
        opening.cancel()
    # Less than the time that the closing handshake waits for the Core.
    _, waiting = await asyncio.wait([opening], timeout=5)
    core.resume()
    assert not waiting
    async with asyncio.timeout(5):
        await core.closed.wait()


@asynccontextmanager
async def connect(
    core: FakeCore, unary: UnaryClient | None = None
) -> AsyncGenerator[Client]:
    """Serves core on a WebSocket and gives a client of it."""
    async with serve(core.handle, "127.0.0.1", 0) as server:
        url = URL(host="127.0.0.1", port=next(iter(server.sockets)).getsockname()[1])
        yield framer_client(
            stream_client=WebsocketClient(
                encoder=JSONCodec(), registry=create_registry(), base_url=url
            ),
            async_client=AsyncWebsocketClient(
                encoder=JSONCodec(), registry=create_registry(), base_url=url
            ),
            unary=unary or SlowUnaryClient(),
        )
