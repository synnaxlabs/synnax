#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import selectors
import socket
import ssl
import threading
import time
from collections import deque
from collections.abc import Buffer, Callable, MutableMapping
from contextlib import ExitStack
from typing import Any, Literal, Self, override

from pydantic import BaseModel
from websockets.asyncio.client import ClientConnection as AsyncClientConnection, connect
from websockets.client import ClientProtocol
from websockets.exceptions import (
    ConnectionClosed,
    ConnectionClosedError as ConnectionClosedError,
    ConnectionClosedOK,
)
from websockets.sync.client import (
    ClientConnection as SyncClientProtocol,
    connect as sync_connect,
    reconnect as SyncConnector,
)
from websockets.typing import Data

from freighter.context import Context
from freighter.exceptions import EOF, ReceiveOverflow, StreamClosed, Unreachable
from freighter.keep_alive import KeepAlive, Liveness
from freighter.proxy import resolve
from freighter.stream import AsyncStream, AsyncStreamClient, Stream, StreamClient
from freighter.transport import RQ, RS, AsyncMiddlewareCollector, MiddlewareCollector
from freighter.url import URL
from x.codec import Codec
from x.exceptions import ExceptionPayload, Registry

_CONTEXT_CANCELLED_CLOSE_CODE = 1001

# A text message that says the next binary message is a part of a message, and that
# more parts follow it. The last part has no marker.
_PART_MARKER = '{"type":"part"}'


class _Inbox:
    """Joins a message that the server sends in parts, and holds the messages that a
    stream reads ahead. It keeps both between receives, so a receive that times out or
    is canceled loses none."""

    def __init__(self, limit: int) -> None:
        self._limit = limit
        self._held: deque[bytes] = deque()
        self._parts: list[bytes] = []
        # The bytes in _held and _parts.
        self._size = 0
        self._next_is_part = False

    def __bool__(self) -> bool:
        return bool(self._held)

    def add(self, data: str | bytes) -> bytes | None:
        """Adds a received WebSocket message.

        :returns: The full message, or None while parts are missing.
        :raises ReceiveOverflow: If the inbox holds more bytes than its limit.
        """
        if data == _PART_MARKER:
            self._next_is_part = True
            return None
        assert isinstance(data, bytes)
        if not self._next_is_part and not self._parts:
            return data
        self._parts.append(data)
        self._grow(len(data))
        if self._next_is_part:
            self._next_is_part = False
            return None
        joined = b"".join(self._parts)
        self._parts = []
        self._size -= len(joined)
        return joined

    def hold(self, msg: bytes) -> None:
        """Holds a full message for a later pop.

        :raises ReceiveOverflow: If the inbox holds more bytes than its limit.
        """
        self._held.append(msg)
        self._grow(len(msg))

    def pop(self) -> bytes:
        """Returns the oldest held message."""
        msg = self._held.popleft()
        self._size -= len(msg)
        return msg

    def clear(self) -> None:
        """Drops the held messages and the parts."""
        self._held.clear()
        self._parts = []
        self._size = 0

    def _grow(self, size: int) -> None:
        self._size += size
        if self._size > self._limit:
            raise ReceiveOverflow(
                f"stream holds more than {self._limit} bytes of unread messages"
            )


def _handle_close_err(e: ConnectionClosedOK) -> Exception:
    if (
        e.rcvd is not None
        and e.rcvd.code == _CONTEXT_CANCELLED_CLOSE_CODE
        and e.sent is not None
        and e.sent.code == _CONTEXT_CANCELLED_CLOSE_CODE
    ):
        return StreamClosed()
    return EOF()


def _decode_close_exception(
    registry: Registry, exc_pld: ExceptionPayload | None
) -> Exception:
    # A close without an error is a clean close.
    exc = registry.decode(exc_pld)
    return EOF() if exc is None else exc


class Message[P: BaseModel](BaseModel):
    type: Literal["data", "close", "open"]
    payload: P | None = None
    error: ExceptionPayload | None = None


def _new_res_msg_t(res_t: type[RS]) -> type[Message[RS]]:
    class _ResMsg(Message[RS]):
        payload: RS | None = None

        @override
        @classmethod
        def model_validate(
            cls,
            obj: Any,
            *,
            strict: bool | None = None,
            extra: Literal["allow", "ignore", "forbid"] | None = None,
            from_attributes: bool | None = None,
            context: Any | None = None,
            by_alias: bool | None = None,
            by_name: bool | None = None,
        ) -> Self:
            obj["payload"] = res_t.model_validate(
                obj["payload"],
                strict=strict,
                extra=extra,
                from_attributes=from_attributes,
                context=context,
                by_alias=by_alias,
                by_name=by_name,
            )
            return super().model_validate(
                obj,
                strict=strict,
                extra=extra,
                from_attributes=from_attributes,
                context=context,
                by_alias=by_alias,
                by_name=by_name,
            )

    return _ResMsg


class AsyncWebsocketStream(AsyncStream[RQ, RS]):
    """An implementation of AsyncStream that is backed by a WebSocket."""

    _encoder: Codec
    _registry: Registry
    _internal: AsyncClientConnection
    _server_closed: Exception | None
    _send_closed: bool
    _res_msg_t: type[Message[RS]]
    _inbox: _Inbox
    _liveness: Liveness
    _recv_closed: ConnectionClosed | None

    def __init__(
        self,
        *,
        encoder: Codec,
        registry: Registry,
        ws: AsyncClientConnection,
        res_t: type[RS],
        liveness: Liveness,
        receive_limit: int,
    ):
        self._encoder = encoder
        self._registry = registry
        self._internal = ws
        self._send_closed = False
        self._server_closed = None
        self._res_msg_t = _new_res_msg_t(res_t)
        self._inbox = _Inbox(receive_limit)
        self._liveness = liveness
        self._recv_closed = None

    @override
    async def receive(self, *, timeout: float | None = None) -> RS:
        """Implements the AsyncStream protocol."""
        end = None if timeout is None else time.monotonic() + timeout
        server_closed = self._server_closed
        if server_closed is not None:
            raise server_closed

        try:
            data = await self._next(end)
        except ConnectionClosedOK as e:
            raise _handle_close_err(e) from e
        except ReceiveOverflow as e:
            self._fail(e)
            raise
        msg = self._encoder.decode(data, self._res_msg_t)

        if msg.type == "close":
            raise await self._close_server(msg.error)

        assert msg.payload is not None
        return msg.payload

    @override
    async def send(self, payload: RQ) -> None:
        """Implements the AsyncStream protocol."""
        encoded = _encode_send(
            self._encoder, self._server_closed, self._send_closed, payload
        )
        try:
            await self._internal.send(encoded)
        except ConnectionClosedOK as e:
            raise _handle_close_err(e) from e

    async def receive_open_ack(self, end: float | None) -> None:
        """Waits until end, in time.monotonic seconds, for the server to ack the open.
        None sets no limit. Closes the connection on failure."""
        try:
            try:
                msg = await self._next(end)
            except TimeoutError as e:
                # The closing handshake would hold the caller on a hung server.
                self._internal.transport.abort()
                raise TimeoutError(_OPEN_TIMEOUT_MSG) from e
            _check_open_ack(self._registry, self._encoder.decode(msg, Message))
            _drop_ping_timeout(self._internal, self._liveness)
        except asyncio.CancelledError:
            # The closing handshake would hold the canceled caller on a hung server.
            self._internal.transport.abort()
            raise
        except BaseException:
            await self.close()
            raise

    @override
    async def close_send(self) -> None:
        """Implements the AsyncStream protocol."""
        if self._send_closed or self._server_closed is not None:
            return

        msg = Message[RQ](type="close", payload=None, error=None)
        try:
            await self._internal.send(self._encoder.encode(msg))
        except ConnectionClosedOK as e:
            raise _handle_close_err(e) from e
        finally:
            self._send_closed = True

    @override
    async def close(self) -> None:
        """Implements the AsyncStream protocol."""
        try:
            await self._internal.close()
        except asyncio.CancelledError:
            self._internal.transport.abort()
            raise

    async def _close_server(self, exc_pld: ExceptionPayload | None) -> Exception:
        if self._server_closed is not None:
            return self._server_closed
        try:
            self._server_closed = _decode_close_exception(self._registry, exc_pld)
            return self._server_closed
        finally:
            await self.close()

    def _fail(self, exc: Exception) -> Exception:
        self._inbox.clear()
        self._server_closed = exc
        self._internal.transport.abort()
        return exc

    async def _next(self, end: float | None) -> bytes:
        while True:
            # Reading ahead only once the held messages are out keeps a slow reader
            # from holding without bound.
            if not self._inbox:
                await self._read_ahead(end)
            if self._inbox:
                return self._inbox.pop()
            if self._recv_closed is not None:
                raise self._recv_closed
            remaining = self._liveness.remaining()
            left = None if end is None else end - time.monotonic()
            caller_first = left is not None and (remaining is None or left <= remaining)
            try:
                data = await _recv_within(
                    self._internal, left if caller_first else remaining
                )
            except TimeoutError:
                if caller_first:
                    raise
                continue
            msg = _take(self._inbox, self._liveness, data)
            if msg is not None:
                return msg

    async def _read_ahead(self, end: float | None) -> None:
        # Reads ahead past the deadline, holding data, until a keep-alive that the
        # server sent within the timeout shows that the link is live. A close ends the
        # read-ahead, and the held messages go out before it.
        while self._recv_closed is None and self._liveness.overdue():
            wait = self._liveness.grace()
            left = None if end is None else end - time.monotonic()
            caller_first = left is not None and wait > 0 and left < wait
            try:
                data = await _recv_within(
                    self._internal, left if caller_first else wait
                )
            except TimeoutError:
                if caller_first:
                    raise
                # More waits are left, or Windows ended this one before its timeout.
                if self._liveness.grace() > 0:
                    continue
                raise self._fail(self._liveness.unreachable()) from None
            except ConnectionClosed as e:
                self._recv_closed = e
                return
            _hold(self._inbox, self._liveness, data)


def _take(inbox: _Inbox, liveness: Liveness, data: Data) -> bytes | None:
    """Returns the full message that data completes, or None for a keep-alive or a
    part of a message."""
    if isinstance(data, bytes) or data == _PART_MARKER:
        return inbox.add(data)
    liveness.receive(data)
    return None


def _hold(inbox: _Inbox, liveness: Liveness, data: Data) -> None:
    # A part of a message shows that the link moves, so it restarts the grace period.
    if isinstance(data, bytes):
        liveness.heard()
    msg = _take(inbox, liveness, data)
    if msg is not None:
        inbox.hold(msg)


async def _recv_within(ws: AsyncClientConnection, wait: float | None) -> Data:
    async with asyncio.timeout(wait):
        return await ws.recv()


def _encode_send(
    encoder: Codec, server_closed: Exception | None, send_closed: bool, payload: RQ
) -> bytes:
    """Encodes payload as a data message.

    :raises EOF: If the server closed the stream. The caller finds the close error with
        receive.
    :raises StreamClosed: If the stream closed its send side.
    """
    if server_closed is not None:
        raise EOF()
    if send_closed:
        raise StreamClosed
    return encoder.encode(Message[RQ](type="data", payload=payload, error=None))


def _check_open_ack(registry: Registry, msg: Message[Any]) -> None:
    """Raises the error of msg, or a RuntimeError, when msg is not an open ack."""
    if msg.type == "open":
        return
    exc = registry.decode(msg.error)
    if exc is not None:
        raise exc
    raise RuntimeError(
        f"expected 'open' ack from server, got message type {msg.type!r}"
    )


def _drop_ping_timeout(
    ws: AsyncClientConnection | SyncClientProtocol, liveness: Liveness
) -> None:
    # A server that sends keep-alives sends one before the open ack. The keep-alive
    # then detects stalls, and the ping timeout would fail a caller that pauses its
    # reads: websockets stops reading pongs while its message queue is full. A ping
    # sent before the ack already waits with the timeout, so it counts as answered.
    if not liveness.armed:
        return
    ws.ping_timeout = None
    if isinstance(ws, AsyncClientConnection):
        for future, *_ in ws.pending_pings.values():
            if not future.done():
                future.set_result(0.0)
        return
    with ws.protocol_mutex:
        for event, *_ in ws.pending_pings.values():
            event.set()


def _deadline(timeout: float | None) -> float | None:
    return None if timeout is None else time.monotonic() + timeout


_OPEN_TIMEOUT_MSG = "timed out while waiting for the server to open the stream"
_DEFAULT_OPEN_TIMEOUT = 10.0
_DEFAULT_MAX_SIZE = 2**20
_DEFAULT_RECEIVE_LIMIT = 2**28
_NO_KEEP_ALIVE = KeepAlive(interval=0)


class SyncWebsocketStream(Stream[RQ, RS]):
    _encoder: Codec
    _registry: Registry
    _connection: ExitStack
    _internal: SyncClientProtocol
    _server_closed: Exception | None
    _send_closed: bool
    _res_msg_t: type[Message[RS]]
    _inbox: _Inbox
    _liveness: Liveness
    _recv_closed: ConnectionClosed | None
    # True once receive raised the end of the stream.
    _ended: bool

    def __init__(
        self,
        *,
        encoder: Codec,
        registry: Registry,
        connector: SyncConnector,
        res_t: type[RS],
        liveness: Liveness,
        receive_limit: int,
    ):
        self._encoder = encoder
        self._registry = registry
        self._connection = ExitStack()
        self._internal = self._connection.enter_context(connector)
        self._send_closed = False
        self._server_closed = None
        self._res_msg_t = _new_res_msg_t(res_t)
        self._inbox = _Inbox(receive_limit)
        self._liveness = liveness
        self._recv_closed = None
        self._ended = False

    @override
    def receive(self, *, timeout: float | None = None) -> RS:
        server_closed = self._server_closed
        if server_closed is not None:
            self._ended = True
            raise server_closed

        try:
            data = self._next(timeout)
        except ConnectionClosed as e:
            self._ended = True
            if isinstance(e, ConnectionClosedOK):
                raise _handle_close_err(e) from e
            raise
        except Unreachable:
            self._ended = True
            raise
        except ReceiveOverflow as e:
            self._ended = True
            self._fail(e)
            raise
        msg = self._encoder.decode(data, self._res_msg_t)

        if msg.type == "close":
            self._ended = True
            raise self._close_server(msg.error)

        assert msg.payload is not None
        return msg.payload

    @override
    def received(self) -> bool:
        # Takes in the messages that already arrived, so that a keep-alive or a part of
        # a message does not count as a response.
        while not self._inbox and not self._ended:
            if self._recv_closed is not None or self._server_closed is not None:
                return True
            try:
                _hold(self._inbox, self._liveness, self._internal.recv(0))
            except TimeoutError:
                if not self._liveness.overdue() or self._liveness.grace() > 0:
                    return False
                self._fail(self._liveness.unreachable())
            except ConnectionClosed as e:
                self._recv_closed = e
            except ReceiveOverflow as e:
                self._fail(e)
        return bool(self._inbox)

    def receive_open_ack(self, end: float | None) -> None:
        """Waits until end, in time.monotonic seconds, for the server to ack the open.
        None sets no limit. Closes the connection on failure."""
        try:
            try:
                msg = self._next(None if end is None else end - time.monotonic())
            except TimeoutError as e:
                # The closing handshake would hold the caller on a hung server.
                self._internal.close_socket()
                raise TimeoutError(_OPEN_TIMEOUT_MSG) from e
            _check_open_ack(self._registry, self._encoder.decode(msg, self._res_msg_t))
            _drop_ping_timeout(self._internal, self._liveness)
        except BaseException:
            self._connection.close()
            raise

    @override
    def send(self, payload: RQ) -> None:
        encoded = _encode_send(
            self._encoder, self._server_closed, self._send_closed, payload
        )
        try:
            self._internal.send(encoded)
        except ConnectionClosedOK as e:
            raise _handle_close_err(e) from e

    @override
    def close_send(self) -> None:
        if self._send_closed or self._server_closed is not None:
            return

        msg = Message[RQ](type="close", payload=None, error=None)
        try:
            self._internal.send(self._encoder.encode(msg))
        except ConnectionClosedOK as e:
            raise _handle_close_err(e) from e
        finally:
            self._send_closed = True

    @override
    def close(self) -> None:
        """Implements the Stream protocol."""
        if self._server_closed is None:
            self._server_closed = EOF()
        self._internal.close_socket()
        self._connection.close()

    def _close_server(self, exc_pld: ExceptionPayload | None) -> Exception:
        if self._server_closed is not None:
            return self._server_closed
        try:
            self._server_closed = _decode_close_exception(self._registry, exc_pld)
            return self._server_closed
        finally:
            self._connection.close()

    def _fail(self, exc: Exception) -> Exception:
        self._inbox.clear()
        self._server_closed = exc
        self._internal.close_socket()
        return exc

    def _next(self, timeout: float | None) -> bytes:
        end = None if timeout is None else time.monotonic() + timeout
        while True:
            if not self._inbox:
                self._read_ahead(end)
            if self._inbox:
                return self._inbox.pop()
            if self._recv_closed is not None:
                raise self._recv_closed
            remaining = self._liveness.remaining()
            left = None if end is None else end - time.monotonic()
            caller_first = left is not None and (remaining is None or left <= remaining)
            try:
                data = self._internal.recv(left if caller_first else remaining)
            except TimeoutError:
                if caller_first:
                    raise
                continue
            msg = _take(self._inbox, self._liveness, data)
            if msg is not None:
                return msg

    def _read_ahead(self, end: float | None) -> None:
        # Reads ahead past the deadline, holding data, until a keep-alive that the
        # server sent within the timeout shows that the link is live. A close ends the
        # read-ahead, and the held messages go out before it.
        while self._recv_closed is None and self._liveness.overdue():
            wait = self._liveness.grace()
            left = None if end is None else end - time.monotonic()
            caller_first = left is not None and wait > 0 and left < wait
            try:
                data = self._internal.recv(left if caller_first else wait)
            except TimeoutError:
                if caller_first:
                    raise
                # More waits are left, or Windows ended this one before its timeout.
                if self._liveness.grace() > 0:
                    continue
                raise self._fail(self._liveness.unreachable()) from None
            except ConnectionClosed as e:
                self._recv_closed = e
                return
            _hold(self._inbox, self._liveness, data)


class _TLSSocket(socket.socket):
    """A TLS socket that one thread can read while another writes. OpenSSL breaks
    when a TLS 1.3 session ticket arrives during a concurrent write, so this socket
    serializes every SSL call and waits for the socket outside the lock.
    """

    _tls: ssl.SSLSocket
    _lock: threading.Lock
    _timeout: float | None
    _wake_read: socket.socket
    _wake_write: socket.socket

    def __init__(self, tls: ssl.SSLSocket) -> None:
        super().__init__(tls.family, tls.type, tls.proto, socket.dup(tls.fileno()))
        tls.setblocking(False)
        self._tls = tls
        self._lock = threading.Lock()
        self._timeout = None
        self._wake_read, self._wake_write = socket.socketpair()

    @override
    def settimeout(self, value: float | None) -> None:
        self._timeout = value

    @override
    def recv(self, bufsize: int, flags: int = 0, /) -> bytes:
        return self._run(self._tls.recv, bufsize, flags)

    @override
    def sendall(self, data: Buffer, flags: int = 0, /) -> None:
        view = memoryview(data).cast("B")
        while view:
            view = view[self._run(self._tls.send, view, flags) :]

    @override
    def shutdown(self, how: int, /) -> None:
        with self._lock:
            self._tls.shutdown(how)

    @override
    def close(self) -> None:
        self._wake_write.close()
        with self._lock:
            self._tls.close()
        self._wake_read.close()
        super().close()

    def _run[T](self, call: Callable[..., T], *args: Any) -> T:
        # Most calls succeed at once, so the selector is built only on a wait.
        selector: selectors.BaseSelector | None = None
        try:
            while True:
                with self._lock:
                    try:
                        return call(*args)
                    except ssl.SSLWantReadError:
                        event = selectors.EVENT_READ
                    except ssl.SSLWantWriteError:
                        event = selectors.EVENT_WRITE
                if selector is None:
                    selector = selectors.DefaultSelector()
                    selector.register(self._wake_read, selectors.EVENT_READ)
                selector.register(self._tls, event)
                ready = selector.select(self._timeout)
                selector.unregister(self._tls)
                if not ready:
                    raise TimeoutError("timed out waiting for the socket")
                if any(key.fileobj is self._wake_read for key, _ in ready):
                    raise OSError("socket closed")
        finally:
            if selector is not None:
                selector.close()


class _SyncConnection(SyncClientProtocol):
    """Reads and writes a TLS connection through a _TLSSocket."""

    def __init__(
        self, sock: socket.socket, protocol: ClientProtocol, **kwargs: Any
    ) -> None:
        if isinstance(sock, ssl.SSLSocket):
            sock = _TLSSocket(sock)
        super().__init__(sock, protocol, **kwargs)


class _Base:
    _endpoint: URL
    _encoder: Codec
    _registry: Registry
    _max_message_size: int
    _receive_limit: int
    _ssl_context: ssl.SSLContext | None
    _proxy: str | None
    _keep_alive: KeepAlive
    _open_timeout: float | None
    _kwargs: dict[str, Any]

    def __init__(
        self,
        *,
        encoder: Codec,
        registry: Registry,
        base_url: URL,
        max_message_size: int = _DEFAULT_MAX_SIZE,
        receive_limit: int = _DEFAULT_RECEIVE_LIMIT,
        ssl_context: ssl.SSLContext | None = None,
        keep_alive: KeepAlive = _NO_KEEP_ALIVE,
        open_timeout: float | None = _DEFAULT_OPEN_TIMEOUT,
        **kwargs: Any,
    ) -> None:
        """
        :param encoder: The encoder to use for this client.
        :param registry: Decodes the errors that the server sends.
        :param base_url: A base url to use as a prefix for all requests.
        :param max_message_size: The maximum size in bytes of one WebSocket message to
            receive. The server can send a larger message in parts.
        :param receive_limit: The bytes of unread messages and of message parts not yet
            joined that a stream may hold. A stream that passes it fails with
            ReceiveOverflow.
        :param ssl_context: The TLS context that verifies the server. The client uses
            TLS when set and a plain connection when None.
        :param keep_alive: Detects a stream that stalls. Defaults to no keep-alives. A
            stream to a server that sends keep-alives ignores the ping timeout in
            kwargs.
        :param open_timeout: The seconds that a stream may take to open, from the dial
            to the server's open ack. A stream that takes longer raises TimeoutError.
            None sets no limit.
        :param kwargs: Options for the websockets connect function.

        The client connects through the proxy that freighter.proxy.resolve picks for
        base_url.
        """
        # Runs the init of the middleware collector that the subclass mixes in.
        super().__init__()
        self._keep_alive = keep_alive
        self._open_timeout = open_timeout
        self._encoder = encoder
        self._registry = registry
        self._ssl_context = ssl_context
        self._endpoint = base_url.replace(
            protocol="ws" if ssl_context is None else "wss"
        )
        self._max_message_size = max_message_size
        self._receive_limit = receive_limit
        self._proxy = resolve(base_url, secure=ssl_context is not None)
        self._kwargs = kwargs

    def _with_encoder(self, encoder: Codec) -> Self:
        return type(self)(
            encoder=encoder,
            registry=self._registry,
            base_url=self._endpoint,
            max_message_size=self._max_message_size,
            receive_limit=self._receive_limit,
            ssl_context=self._ssl_context,
            keep_alive=self._keep_alive,
            open_timeout=self._open_timeout,
            **self._kwargs,
        )

    def additional_headers(self, others: MutableMapping[str, str]) -> dict[str, str]:
        return {"Content-Type": self._encoder.content_type(), **others}

    def _url(self, target: str) -> str:
        return self._endpoint.child(target).stringify() + self._keep_alive.query()

    def _liveness(self, target: str) -> Liveness:
        return Liveness(self._keep_alive, self._endpoint.child(target).stringify())


class AsyncWebsocketClient(_Base, AsyncMiddlewareCollector, AsyncStreamClient):
    """An implementation of AsyncStreamClient that is backed by a WebSocket"""

    @override
    async def stream(
        self,
        target: str,
        _req_t: type[RQ],
        res_t: type[RS],
    ) -> AsyncStream[RQ, RS]:
        """Implements the AsyncStreamClient protocol."""
        socket_container: list[AsyncWebsocketStream[RQ, RS] | None] = [None]

        async def finalizer(ctx: Context) -> Context:
            out_ctx = Context(protocol="websocket", target=target, role="client")
            end = _deadline(self._open_timeout)
            ws = await connect(
                self._url(target),
                additional_headers=self.additional_headers(ctx.params),
                max_size=self._max_message_size,
                ssl=self._ssl_context,
                proxy=self._proxy,
                open_timeout=self._open_timeout,
                **self._kwargs,
            )
            socket = AsyncWebsocketStream[RQ, RS](
                encoder=self._encoder,
                registry=self._registry,
                ws=ws,
                res_t=res_t,
                liveness=self._liveness(target),
                receive_limit=self._receive_limit,
            )
            await socket.receive_open_ack(end)
            socket_container[0] = socket
            return out_ctx

        await self.exec(
            Context(protocol="websocket", target=target, role="client"),
            finalizer=finalizer,
        )

        socket = socket_container[0]
        assert socket is not None
        return socket

    @override
    def with_codec(self, codec: Codec) -> "AsyncWebsocketClient":
        """
        Create a new client with a different codec.

        :param codec: The codec to use for the new client
        :returns: A new AsyncWebsocketClient with the specified codec
        """
        client = self._with_encoder(codec)
        client.use(*self._middleware)
        return client


class WebsocketClient(_Base, MiddlewareCollector, StreamClient):
    @override
    def stream(
        self,
        target: str,
        req_t: type[RQ],
        res_t: type[RS],
    ) -> SyncWebsocketStream[RQ, RS]:
        socket_container: list[SyncWebsocketStream[RQ, RS] | None] = [None]

        def finalizer(ctx: Context) -> Context:
            out_ctx = Context(protocol="websocket", target=target, role="client")
            end = _deadline(self._open_timeout)
            connector = sync_connect(
                self._url(target),
                additional_headers=self.additional_headers(ctx.params),
                max_size=self._max_message_size,
                legacy=False,
                ssl=self._ssl_context,
                proxy=self._proxy,
                open_timeout=self._open_timeout,
                create_connection=_SyncConnection,
                **self._kwargs,
            )
            socket = SyncWebsocketStream[RQ, RS](
                encoder=self._encoder,
                registry=self._registry,
                connector=connector,
                res_t=res_t,
                liveness=self._liveness(target),
                receive_limit=self._receive_limit,
            )
            socket.receive_open_ack(end)
            socket_container[0] = socket
            return out_ctx

        self.exec(
            Context(protocol="websocket", target=target, role="client"),
            finalizer=finalizer,
        )
        socket = socket_container[0]
        assert socket is not None
        return socket

    @override
    def with_codec(self, codec: Codec) -> "WebsocketClient":
        """
        Create a new client with a different codec.

        :param codec: The codec to use for the new client
        :returns: A new WebsocketClient with the specified codec
        """
        client = self._with_encoder(codec)
        client.use(*self._middleware)
        return client
