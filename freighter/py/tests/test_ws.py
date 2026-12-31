#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import threading
import time
from collections.abc import AsyncIterator, Iterator
from contextlib import asynccontextmanager
from typing import Literal, override
from uuid import uuid4

import pytest
from pydantic import BaseModel
from websockets.asyncio.server import (
    ServerConnection as AsyncServerConnection,
    serve as async_serve,
)
from websockets.protocol import State
from websockets.sync.server import ServerConnection

import freighter.exceptions
from freighter.context import Context
from freighter.http import HTTPClient
from freighter.stream import Stream
from freighter.transport import AsyncNext, Empty, Next, P
from freighter.url import URL
from freighter.websocket import (
    AsyncWebsocketClient,
    ConnectionClosedError,
    Message as WebsocketMessage,
    WebsocketClient,
)
from x.codec import Codec, JSONCodec

from .interface import (
    Error,
    Message,
    create_async_ws_client,
    create_http_client,
    create_ws_client,
)
from .ws_server import serve_in_thread


class MyVerySpecialCustomCodec(Codec):
    """A custom codec that uses JSON for encoding and decoding."""

    base = JSONCodec()

    @override
    def content_type(self) -> str:
        return "application/json"

    @override
    def encode(self, data: BaseModel) -> bytes:
        if isinstance(data, WebsocketMessage):
            data.payload = Message(id=4200, message="the key to the universe")
        return self.base.encode(data)

    @override
    def decode(self, data: bytes, pld_t: type[P]) -> P:
        return self.base.decode(data, pld_t)


@pytest.fixture
def async_client(endpoint: URL) -> AsyncWebsocketClient:
    ws_endpoint = endpoint.child("stream")
    return create_async_ws_client(ws_endpoint)


@pytest.fixture
def sync_client(endpoint: URL) -> WebsocketClient:
    ws_endpoint = endpoint.child("stream")
    return create_ws_client(ws_endpoint)


@pytest.fixture
def unary_client(endpoint: URL) -> HTTPClient:
    return create_http_client(endpoint.child("unary"))


@pytest.fixture
def errorless_close_endpoint(host: str) -> Iterator[URL]:
    """Serves a stream that acks the open, then closes without an error."""
    codec = JSONCodec()

    def handler(ws: ServerConnection) -> None:
        ws.send(codec.encode(WebsocketMessage[Empty](type="open", payload=Empty())))
        ws.send(codec.encode(WebsocketMessage[Empty](type="close", payload=Empty())))
        for _ in ws:
            pass

    with serve_in_thread(handler, host) as url:
        yield url


class TestServerCloseWithoutError:
    @pytest.mark.asyncio
    async def test_async(self, errorless_close_endpoint: URL) -> None:
        """Should raise EOF when the server closes without an error."""
        client = create_async_ws_client(errorless_close_endpoint)
        stream = await client.stream("/", Empty, Empty)
        with pytest.raises(freighter.EOF):
            await stream.receive()
        with pytest.raises(freighter.EOF):
            await stream.receive()

    def test_sync(self, errorless_close_endpoint: URL) -> None:
        """Should raise EOF when the server closes without an error."""
        client = create_ws_client(errorless_close_endpoint)
        stream = client.stream("/", Empty, Empty)
        with pytest.raises(freighter.EOF):
            stream.receive()
        with pytest.raises(freighter.EOF):
            stream.receive()


@pytest.fixture
def server_close_endpoint(host: str) -> Iterator[tuple[URL, threading.Event]]:
    """Serves a stream that acks the open, then closes the connection. Sets the event
    once the close handshake completes."""
    codec = JSONCodec()
    closed = threading.Event()

    def handler(ws: ServerConnection) -> None:
        ws.send(codec.encode(WebsocketMessage[Empty](type="open", payload=Empty())))
        ws.close()
        closed.set()

    with serve_in_thread(handler, host) as url:
        yield url, closed


@pytest.mark.asyncio
class TestAsyncServerCloseConnection:
    async def test_receive(
        self, server_close_endpoint: tuple[URL, threading.Event]
    ) -> None:
        """Should raise EOF when the server closes the connection."""
        url, _ = server_close_endpoint
        client = create_async_ws_client(url)
        stream = await client.stream("/", Empty, Empty)
        with pytest.raises(freighter.EOF):
            await stream.receive()

    async def test_close_send(
        self, server_close_endpoint: tuple[URL, threading.Event]
    ) -> None:
        """Should raise EOF when closing the send side after the server closes the
        connection."""
        url, closed = server_close_endpoint
        client = create_async_ws_client(url)
        stream = await client.stream("/", Empty, Empty)
        assert await asyncio.to_thread(closed.wait, 2)
        with pytest.raises(freighter.EOF):
            await stream.close_send()


@pytest.fixture
def failed_open_endpoint(host: str) -> Iterator[tuple[URL, threading.Event]]:
    """Serves a stream that answers the open with a data message instead of an ack.
    Sets the event once the client closes the connection."""
    codec = JSONCodec()
    closed = threading.Event()

    def handler(ws: ServerConnection) -> None:
        ws.send(codec.encode(WebsocketMessage[Empty](type="data", payload=Empty())))
        for _ in ws:
            pass
        closed.set()

    with serve_in_thread(handler, host) as url:
        yield url, closed


class TestFailedOpen:
    @pytest.mark.asyncio
    async def test_async(
        self, failed_open_endpoint: tuple[URL, threading.Event]
    ) -> None:
        """Should close the connection when the server does not ack the open."""
        url, closed = failed_open_endpoint
        client = create_async_ws_client(url)
        with pytest.raises(RuntimeError):
            await client.stream("/", Empty, Empty)
        assert await asyncio.to_thread(closed.wait, 2)

    @pytest.mark.asyncio
    async def test_async_canceled(self, host: str) -> None:
        """Should drop the connection at once when the open is canceled while the server
        hangs."""
        accepted: asyncio.Future[AsyncServerConnection] = asyncio.Future()

        async def handler(ws: AsyncServerConnection) -> None:
            ws.transport.pause_reading()
            accepted.set_result(ws)
            await ws.wait_closed()

        async with async_serve(handler, host, 0) as server:
            port = next(iter(server.sockets)).getsockname()[1]
            client = create_async_ws_client(URL(host=host, port=port))
            opening = asyncio.create_task(client.stream("/", Empty, Empty))
            ws = await accepted
            # Lets the client finish the handshake and wait for the open ack.
            await asyncio.sleep(0.05)
            opening.cancel()
            # Less than the time that the closing handshake waits for the server.
            _, waiting = await asyncio.wait([opening], timeout=5)
            ws.transport.resume_reading()
            assert not waiting
            assert opening.cancelled()
            async with asyncio.timeout(5):
                await ws.wait_closed()

    def test_sync(self, failed_open_endpoint: tuple[URL, threading.Event]) -> None:
        """Should close the connection when the server does not ack the open."""
        url, closed = failed_open_endpoint
        client = create_ws_client(url)
        with pytest.raises(RuntimeError):
            client.stream("/", Empty, Empty)
        assert closed.wait(2)


@asynccontextmanager
async def _silent_server(host: str) -> AsyncIterator[tuple[URL, asyncio.Event]]:
    """Serves streams that it never acks, and stops reading, so it never answers the
    closing handshake. Sets the event once the client drops the connection."""
    dropped = asyncio.Event()
    release = asyncio.Event()

    async def handler(ws: AsyncServerConnection) -> None:
        ws.transport.pause_reading()
        await release.wait()
        ws.transport.resume_reading()
        await ws.wait_closed()
        dropped.set()

    async with async_serve(handler, host, 0) as server:
        port = next(iter(server.sockets)).getsockname()[1]
        try:
            yield URL(host=host, port=port), dropped
        finally:
            release.set()
            async with asyncio.timeout(5):
                await dropped.wait()


@pytest.mark.asyncio
class TestOpenTimeout:
    async def test_async(self, host: str) -> None:
        """Should raise TimeoutError and drop the connection at once when the server
        does not ack the open in time."""
        async with _silent_server(host) as (url, _):
            client = create_async_ws_client(url, open_timeout=0.5)
            # Less than the time that the closing handshake waits for the server.
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError, match="to open the stream"):
                    await client.stream("/", Empty, Empty)

    async def test_sync(self, host: str) -> None:
        """Should raise TimeoutError and drop the connection at once when the server
        does not ack the open in time."""
        async with _silent_server(host) as (url, _):
            client = create_ws_client(url, open_timeout=0.5)
            # Less than the time that the closing handshake waits for the server.
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError, match="to open the stream"):
                    await asyncio.to_thread(client.stream, "/", Empty, Empty)

    async def test_with_codec(self, host: str) -> None:
        """Should keep the limit in a client with another codec."""
        async with _silent_server(host) as (url, _):
            client = create_async_ws_client(url, open_timeout=0.5)
            async with asyncio.timeout(5):
                with pytest.raises(TimeoutError, match="to open the stream"):
                    await client.with_codec(JSONCodec()).stream("/", Empty, Empty)


@asynccontextmanager
async def _stalled_stream(
    host: str,
) -> AsyncIterator[tuple[Stream[Empty, Empty], AsyncServerConnection]]:
    """Opens a sync stream on a server that acks the open, then stops reading, so it
    never answers the closing handshake."""
    accepted: asyncio.Future[AsyncServerConnection] = asyncio.Future()

    async def handler(ws: AsyncServerConnection) -> None:
        await ws.send(
            JSONCodec().encode(WebsocketMessage[Empty](type="open", payload=Empty()))
        )
        ws.transport.pause_reading()
        accepted.set_result(ws)
        await ws.wait_closed()

    async with async_serve(handler, host, 0) as server:
        port = next(iter(server.sockets)).getsockname()[1]
        client = create_ws_client(URL(host=host, port=port))
        stream = await asyncio.to_thread(client.stream, "/", Empty, Empty)
        ws = await accepted
        try:
            yield stream, ws
        finally:
            ws.transport.resume_reading()


@pytest.mark.asyncio
class TestSyncLocalClose:
    async def test_no_handshake_wait(self, host: str) -> None:
        """Should drop the connection at once when the server does not answer the
        closing handshake."""
        async with _stalled_stream(host) as (stream, ws):
            # Less than the time that the closing handshake waits for the server.
            async with asyncio.timeout(5):
                await asyncio.to_thread(stream.close)
            ws.transport.resume_reading()
            async with asyncio.timeout(5):
                await ws.wait_closed()

    async def test_after_close(self, host: str) -> None:
        """Should raise EOF on a receive and a send, and do nothing on a close send,
        after a local close."""
        async with _stalled_stream(host) as (stream, _):
            async with asyncio.timeout(5):
                await asyncio.to_thread(stream.close)
            with pytest.raises(freighter.EOF):
                stream.receive()
            with pytest.raises(freighter.EOF):
                stream.receive(timeout=0)
            with pytest.raises(freighter.EOF):
                stream.send(Empty())
            stream.close_send()


class TestWithCodec:
    @pytest.mark.asyncio
    async def test_async_max_message_size(self, errorless_close_endpoint: URL) -> None:
        """Should keep the maximum message size of the original client."""
        client = create_async_ws_client(
            errorless_close_endpoint, max_message_size=8
        ).with_codec(JSONCodec())
        with pytest.raises(ConnectionClosedError):
            await client.stream("/", Empty, Empty)

    def test_sync_max_message_size(self, errorless_close_endpoint: URL) -> None:
        """Should keep the maximum message size of the original client."""
        client = create_ws_client(
            errorless_close_endpoint, max_message_size=8
        ).with_codec(JSONCodec())
        with pytest.raises(ConnectionClosedError):
            client.stream("/", Empty, Empty)


_PART_SIZE = 64
_LONG = "x" * 1000


def _encode(type_: Literal["data", "open"], id_: int, message: str) -> bytes:
    msg = Message(id=id_, message=message)
    return JSONCodec().encode(WebsocketMessage[Message](type=type_, payload=msg))


@pytest.fixture
def parts_endpoint(host: str) -> Iterator[tuple[URL, threading.Event]]:
    """Serves a stream that sends a message in parts, then a whole message. The
    server sends the first part marker, then waits for the event before the rest."""
    resume = threading.Event()

    def handler(ws: ServerConnection) -> None:
        ws.send(_encode("open", 0, ""))
        encoded = _encode("data", 1, _LONG)
        for start in range(0, len(encoded), _PART_SIZE):
            end = start + _PART_SIZE
            if end < len(encoded):
                ws.send('{"type":"part"}')
            resume.wait(5)
            ws.send(encoded[start:end])
        ws.send(_encode("data", 2, "done"))
        for _ in ws:
            pass

    with serve_in_thread(handler, host) as url:
        yield url, resume
        resume.set()


@pytest.fixture
def fragments_endpoint(host: str) -> Iterator[tuple[URL, threading.Event]]:
    """Returns the URL of a server that sends a message in two WebSocket fragments, the
    second one once the event is set, and then a second message.
    """
    resume = threading.Event()

    def handler(ws: ServerConnection) -> None:
        ws.send(_encode("open", 0, ""))
        encoded = _encode("data", 1, _LONG)

        def fragments() -> Iterator[bytes]:
            yield encoded[:_PART_SIZE]
            resume.wait(5)
            yield encoded[_PART_SIZE:]

        ws.send(fragments())
        ws.send(_encode("data", 2, "done"))
        for _ in ws:
            pass

    with serve_in_thread(handler, host) as url:
        yield url, resume
        resume.set()


_BURST = 500


async def _send_burst(ws: AsyncServerConnection) -> None:
    """Sends numbered messages with short gaps, then a close without an error."""
    codec = JSONCodec()
    for i in range(_BURST + 1):
        msg = WebsocketMessage[Message](
            type="open" if i == 0 else "data", payload=Message(id=i, message="")
        )
        await ws.send(codec.encode(msg))
        if i % 10 == 0:
            await asyncio.sleep(0.001)
    close = WebsocketMessage[Message](type="close", payload=Message(id=0, message=""))
    await ws.send(codec.encode(close))
    await ws.wait_closed()


@pytest.mark.asyncio
class TestAsyncTimeout:
    @pytest.mark.parametrize("endpoint", ["parts_endpoint", "fragments_endpoint"])
    async def test_split_message(
        self, request: pytest.FixtureRequest, endpoint: str
    ) -> None:
        """Should keep the parts or fragments of a message across a receive that times
        out."""
        url, resume = request.getfixturevalue(endpoint)
        stream = await create_async_ws_client(url).stream("/", Message, Message)
        with pytest.raises(TimeoutError):
            await stream.receive(timeout=0.1)
        resume.set()
        assert await stream.receive(timeout=5) == Message(id=1, message=_LONG)
        assert await stream.receive() == Message(id=2, message="done")
        await stream.close()

    @pytest.mark.parametrize("timeout", [0, 0.0001])
    async def test_no_loss(self, host: str, timeout: float) -> None:
        """Should lose and reorder no message while most receives time out."""
        # The server shares the event loop of the client. Under QEMU, a server
        # thread gets almost no GIL time while the client polls without a block.
        async with async_serve(_send_burst, host, 0) as server:
            port = next(iter(server.sockets)).getsockname()[1]
            client = create_async_ws_client(URL(host=host, port=port))
            stream = await client.stream("/", Message, Message)
            ids: list[int] = []
            timeouts = 0
            while True:
                try:
                    msg = await stream.receive(timeout=timeout)
                except TimeoutError:
                    timeouts += 1
                    continue
                except freighter.exceptions.EOF:
                    break
                assert msg.id is not None
                ids.append(msg.id)
        assert ids == list(range(1, _BURST + 1))
        assert timeouts > 0


_LIMIT = 1024


@pytest.fixture
def overflow_endpoint(host: str) -> Iterator[URL]:
    """Serves a stream that sends more parts of one message than _LIMIT allows, and
    never the last part."""

    def handler(ws: ServerConnection) -> None:
        ws.send(_encode("open", 0, ""))
        for _ in range(_LIMIT // _PART_SIZE + 1):
            ws.send('{"type":"part"}')
            ws.send(bytes(_PART_SIZE))
        for _ in ws:
            pass

    with serve_in_thread(handler, host) as url:
        yield url


class TestParts:
    @pytest.mark.asyncio
    async def test_async(self, parts_endpoint: tuple[URL, threading.Event]) -> None:
        """Should join the parts of a message."""
        url, resume = parts_endpoint
        resume.set()
        client = create_async_ws_client(url)
        stream = await client.stream("/", Message, Message)
        assert await stream.receive() == Message(id=1, message=_LONG)
        assert await stream.receive() == Message(id=2, message="done")
        await stream.close()

    @pytest.mark.asyncio
    async def test_async_canceled(
        self, parts_endpoint: tuple[URL, threading.Event]
    ) -> None:
        """Should keep the parts of a message across a canceled receive."""
        url, resume = parts_endpoint
        client = create_async_ws_client(url)
        stream = await client.stream("/", Message, Message)
        with pytest.raises(TimeoutError):
            await asyncio.wait_for(stream.receive(), 0.1)
        resume.set()
        assert await stream.receive() == Message(id=1, message=_LONG)
        assert await stream.receive() == Message(id=2, message="done")
        await stream.close()

    def test_sync(self, parts_endpoint: tuple[URL, threading.Event]) -> None:
        """Should join the parts of a message."""
        url, resume = parts_endpoint
        resume.set()
        client = create_ws_client(url)
        stream = client.stream("/", Message, Message)
        assert stream.receive(timeout=5) == Message(id=1, message=_LONG)
        assert stream.receive() == Message(id=2, message="done")
        stream.close()

    def test_sync_timeout(self, parts_endpoint: tuple[URL, threading.Event]) -> None:
        """Should keep the parts of a message across a receive that times out."""
        url, resume = parts_endpoint
        client = create_ws_client(url)
        stream = client.stream("/", Message, Message)
        with pytest.raises(TimeoutError):
            stream.receive(timeout=0.1)
        resume.set()
        assert stream.receive(timeout=5) == Message(id=1, message=_LONG)
        assert stream.receive() == Message(id=2, message="done")
        stream.close()

    @pytest.mark.asyncio
    async def test_async_overflow(self, overflow_endpoint: URL) -> None:
        """Should fail the stream when unjoined parts pass the limit."""
        client = create_async_ws_client(overflow_endpoint, receive_limit=_LIMIT)
        stream = await client.stream("/", Message, Message)
        for _ in range(2):
            with pytest.raises(freighter.exceptions.ReceiveOverflow, match="1024"):
                await stream.receive(timeout=5)
        with pytest.raises(freighter.exceptions.EOF):
            await stream.send(Message(id=1, message=""))

    def test_sync_overflow(self, overflow_endpoint: URL) -> None:
        """Should fail the stream when unjoined parts pass the limit."""
        client = create_ws_client(overflow_endpoint, receive_limit=_LIMIT)
        stream = client.stream("/", Message, Message)
        for _ in range(2):
            with pytest.raises(freighter.exceptions.ReceiveOverflow, match="1024"):
                stream.receive(timeout=5)
        with pytest.raises(freighter.exceptions.EOF):
            stream.send(Message(id=1, message=""))

    def test_with_codec_overflow(self, overflow_endpoint: URL) -> None:
        """Should keep the receive limit of the original client."""
        client = create_ws_client(overflow_endpoint, receive_limit=_LIMIT)
        stream = client.with_codec(JSONCodec()).stream("/", Message, Message)
        with pytest.raises(freighter.exceptions.ReceiveOverflow):
            stream.receive(timeout=5)

    def test_at_limit(self, parts_endpoint: tuple[URL, threading.Event]) -> None:
        """Should join a message in parts that is as large as the limit."""
        url, resume = parts_endpoint
        resume.set()
        client = create_ws_client(url, receive_limit=len(_encode("data", 1, _LONG)))
        stream = client.stream("/", Message, Message)
        assert stream.receive(timeout=5) == Message(id=1, message=_LONG)
        assert stream.receive(timeout=5) == Message(id=2, message="done")
        stream.close()


def _wait_received(stream: Stream[Empty, Message]) -> None:
    deadline = time.monotonic() + 5
    while not stream.received():
        assert time.monotonic() < deadline, "the stream received no message"
        time.sleep(0.01)


class TestReceived:
    def test_sync_parts(self, parts_endpoint: tuple[URL, threading.Event]) -> None:
        """Should return False while a message waits for its parts, and True once a
        full message waits to be received."""
        url, resume = parts_endpoint
        stream = create_ws_client(url).stream("/", Empty, Message)
        assert not stream.received()
        resume.set()
        _wait_received(stream)
        assert stream.receive().id == 1
        _wait_received(stream)
        assert stream.receive().id == 2
        stream.close()

    def test_sync_after_receive(self, errorless_close_endpoint: URL) -> None:
        """Should return False when the stream holds no message."""
        stream = create_ws_client(errorless_close_endpoint).stream("/", Empty, Empty)
        with pytest.raises(freighter.EOF):
            stream.receive()
        assert not stream.received()

    def test_sync_overflow(self, overflow_endpoint: URL) -> None:
        """Should fail the stream when the parts that it takes in pass the limit."""
        client = create_ws_client(overflow_endpoint, receive_limit=_LIMIT)
        stream = client.stream("/", Empty, Message)
        _wait_received(stream)
        with pytest.raises(freighter.exceptions.ReceiveOverflow, match="1024"):
            stream.receive()
        assert not stream.received()

    def test_sync_transport_close(self, host: str) -> None:
        """Should return True until receive raises a close that came with no close
        message."""

        def handler(ws: ServerConnection) -> None:
            ws.send(_encode("open", 0, ""))

        with serve_in_thread(handler, host) as url:
            stream = create_ws_client(url).stream("/", Empty, Message)
            _wait_received(stream)
            with pytest.raises(freighter.EOF):
                stream.receive()
            assert not stream.received()


@pytest.mark.ws
@pytest.mark.asyncio
class TestAsyncWebsocket:
    async def test_close(self, async_client: AsyncWebsocketClient) -> None:
        """Should close the connection without waiting for the server."""
        stream = await async_client.stream("/echo", Message, Message)
        await stream.close()
        with pytest.raises(freighter.EOF):
            await stream.send(Message(id=1, message="hello"))

    async def test_basic_exchange(self, async_client: AsyncWebsocketClient) -> None:
        """Should exchange ten echo messages that increment the ID."""
        stream = await async_client.stream("/echo", Message, Message)
        for i in range(10):
            await stream.send(Message(id=i, message="hello"))
            msg = await stream.receive()
            assert msg.id == i + 1
            assert msg.message == "hello"
        await stream.close_send()
        with pytest.raises(freighter.EOF):
            await stream.receive()

    async def test_receive_message_after_close(
        self, async_client: AsyncWebsocketClient
    ) -> None:
        """Should receive a message and EOF error after the server closes the
        connection."""
        stream = await async_client.stream(
            "/sendMessageAfterClientClose", Message, Message
        )
        await stream.close_send()
        # calling should be idempotent
        await stream.close_send()
        msg = await stream.receive()
        assert msg.id == 0
        assert msg.message == "Close Acknowledged"
        with pytest.raises(freighter.EOF):
            await stream.receive()

    async def test_receive_error(self, async_client: AsyncWebsocketClient) -> None:
        """Should correctly decode a custom error from the server."""
        stream = await async_client.stream("/receiveAndExitWithErr", Message, Message)
        await stream.send(Message(id=1, message="hello"))
        with pytest.raises(Error) as exc_info:
            await stream.receive()
        assert exc_info.value.code == 1
        assert exc_info.value.message == "unexpected error"
        await stream.close_send()

    async def test_middleware(self, async_client: AsyncWebsocketClient) -> None:
        dct = {"called": False}

        async def mw(md: Context, next: AsyncNext) -> Context:
            md.params["Test"] = "test"
            dct["called"] = True
            return await next(md)

        async_client.use(mw)
        stream = await async_client.stream("/middlewareCheck", Message, Message)
        await stream.close_send()
        with pytest.raises(freighter.EOF):
            await stream.receive()
        assert dct["called"]

    async def test_server_timeout(
        self, async_client: AsyncWebsocketClient, unary_client: HTTPClient
    ) -> None:
        """Should correctly timeout if the server exceeds a write deadline"""
        stream = await async_client.stream("/slamMessages", Message, Message)
        msg_str = str(uuid4())
        await stream.send(Message(id=1, message=msg_str))
        # The server times out only after the socket buffers fill, which takes a few
        # seconds on a slow runner. The blocking sleep keeps the client from reading.
        deadline = time.monotonic() + 30
        while True:
            res = unary_client.send(
                "/slamMessagesTimeoutCheck", Message(id=1, message=msg_str), Message
            )
            if res.message == "timeout" or time.monotonic() > deadline:
                break
            time.sleep(0.25)
        assert res.message == "timeout"
        with pytest.raises(ConnectionClosedError):
            while True:
                await stream.receive()

    async def test_with_custom_codec(self, async_client: AsyncWebsocketClient) -> None:
        """Should correctly use a custom codec for the websocket client."""
        async_client = async_client.with_codec(MyVerySpecialCustomCodec())
        stream = await async_client.stream("/echo", Message, Message)
        for _ in range(1):
            await stream.send(Message(id=12, message="what we send here is ignored"))
            msg = await stream.receive()
            assert msg.id == 4201
            assert msg.message == "the key to the universe"


@pytest.mark.ws
class TestSyncWebsocket:
    def test_close(self, sync_client: WebsocketClient) -> None:
        """Should close the connection without waiting for the server."""
        stream = sync_client.stream("/echo", Message, Message)
        stream.close()
        with pytest.raises(freighter.EOF):
            stream.send(Message(id=1, message="hello"))

    def test_basic_exchange(self, sync_client: WebsocketClient) -> None:
        stream = sync_client.stream("/echo", Message, Message)
        for i in range(10):
            stream.send(Message(id=i, message="hello"))
            msg = stream.receive()
            assert msg.id == i + 1
            assert msg.message == "hello"
        stream.close_send()
        with pytest.raises(freighter.EOF):
            stream.receive()

    def test_repeated_receive(self, sync_client: WebsocketClient) -> None:
        """Should receive ten messages from the server."""
        stream = sync_client.stream("/respondWithTenMessages", Message, Message)
        c = 0
        while True:
            try:
                msg = stream.receive()
            except freighter.EOF:
                break
            c += 1
            assert msg.message == "hello"
        stream.close_send()
        assert c == 10
        with pytest.raises(freighter.EOF):
            stream.receive()

    def test_middleware(self, sync_client: WebsocketClient) -> None:
        """Should receive ten messages from the server."""
        dct = {"called": False}

        def mw(md: Context, next: Next) -> Context:
            md.params["Test"] = "test"
            dct["called"] = True
            return next(md)

        sync_client.use(mw)
        stream = sync_client.stream("/middlewareCheck", Message, Message)
        stream.close_send()
        with pytest.raises(freighter.EOF):
            stream.receive()
        assert dct["called"]

    def test_middleware_error_on_server(self, sync_client: WebsocketClient) -> None:
        """Should correctly decode and throw an error when the server middleware chain
        fails"""
        with pytest.raises(Error):
            sync_client.stream("/middlewareCheck", Message, Message)

    def test_client_timeout(self, sync_client: WebsocketClient) -> None:
        """Should correctly timeout if the server exceeds a write deadline"""
        stream = sync_client.stream("/echo", Message, Message)
        with pytest.raises(TimeoutError):
            stream.receive(timeout=0.1)
        stream.close_send()
        while True:
            try:
                stream.receive()
            except freighter.EOF:
                break

    def test_timeout_0(self, sync_client: WebsocketClient) -> None:
        """Should return immediately when empty, and the frame once it is available"""
        stream = sync_client.stream("/eventuallyResponseWithMessage", Message, Message)
        stream.send(Message(id=1, message="hello"))
        # The server answers only after the second message, so this poll must come back
        # empty instead of blocking.
        with pytest.raises(TimeoutError):
            stream.receive(timeout=0)
        stream.send(Message(id=2, message="release"))
        msg: Message | None = None
        for _ in range(1000):
            try:
                msg = stream.receive(timeout=0)
                break
            except TimeoutError:
                time.sleep(0.01)
        assert msg is not None, "the server never answered"
        assert msg.id == 1

    def test_receive_error(self, sync_client: WebsocketClient) -> None:
        """Should correctly decode a custom error from the server."""
        stream = sync_client.stream("/receiveAndExitWithErr", Message, Message)
        stream.send(Message(id=1, message="hello"))
        with pytest.raises(Error) as exc_info:
            stream.receive()
        assert exc_info.value.code == 1
        assert exc_info.value.message == "unexpected error"
        stream.close_send()

    def test_exit_immediately_with_err(self, sync_client: WebsocketClient) -> None:
        """Should correctly return the error to the stream"""
        stream = sync_client.stream("/immediatelyExitWithErr", Message, Message)
        for _ in range(100):
            try:
                stream.send(Message(id=1, message="hello"))
            except freighter.EOF:
                break
        with pytest.raises(Error) as exc_info:
            stream.receive()
        assert exc_info.value.code == 1
        assert exc_info.value.message == "unexpected error"
        stream.close_send()

    def test_with_custom_codec(self, sync_client: WebsocketClient) -> None:
        """Should correctly use a custom codec for the websocket client."""
        sync_client = sync_client.with_codec(MyVerySpecialCustomCodec())
        stream = sync_client.stream("/echo", Message, Message)
        for _ in range(1):
            stream.send(Message(id=12, message="what we send here is ignored"))
            msg = stream.receive()
            assert msg.id == 4201
            assert msg.message == "the key to the universe"

    def test_connection_closed_after_server_close(
        self, sync_client: WebsocketClient
    ) -> None:
        """Should open the connection on stream and close it once the server closes."""
        stream = sync_client.stream("/echo", Message, Message)
        state = stream._internal.state
        assert state is State.OPEN
        stream.close_send()
        with pytest.raises(freighter.EOF):
            stream.receive()
        state = stream._internal.state
        assert state is State.CLOSED


class TestContext:
    def test_sync_protocol_and_target(self, sync_client: WebsocketClient) -> None:
        """Should give middleware the websocket protocol and the stream target."""
        contexts: list[Context] = []

        def mw(ctx: Context, _: Next) -> Context:
            contexts.append(ctx)
            raise RuntimeError("stop")

        sync_client.use(mw)
        with pytest.raises(RuntimeError, match="stop"):
            sync_client.stream("/echo", Message, Message)
        assert contexts[0].protocol == "websocket"
        assert contexts[0].target == "/echo"

    @pytest.mark.asyncio
    async def test_async_protocol_and_target(
        self, async_client: AsyncWebsocketClient
    ) -> None:
        """Should give middleware the websocket protocol and the stream target."""
        contexts: list[Context] = []

        async def mw(ctx: Context, _: AsyncNext) -> Context:
            contexts.append(ctx)
            raise RuntimeError("stop")

        async_client.use(mw)
        with pytest.raises(RuntimeError, match="stop"):
            await async_client.stream("/echo", Message, Message)
        assert contexts[0].protocol == "websocket"
        assert contexts[0].target == "/echo"
