#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import contextlib
import functools
import socket
import ssl
import sys
import time
import warnings
from collections.abc import Callable, Sequence
from typing import Any, Self, override

import truststore
from pydantic import BaseModel, SerializeAsAny
from urllib3 import Retry, Timeout
from urllib3.connection import HTTPConnection
from urllib3.exceptions import ConnectTimeoutError, MaxRetryError, ProxyError
from urllib3.response import BaseHTTPResponse

from alamos import Instrumentation
from freighter import (
    URL,
    AsyncMiddleware,
    AsyncNext,
    AsyncWebsocketClient,
    Context,
    Empty,
    FileTransport,
    HTTPClient,
    Interrupted,
    KeepAlive,
    Middleware,
    Next,
    Timeout as FreighterTimeout,
    UnaryClient,
    Unreachable,
    WebsocketClient,
    async_instrumentation_middleware,
    instrumentation_middleware,
)
from synnax.exceptions import InProgressError
from synnax.telem import CrudeTimeSpan, TimeSpan
from x.codec import JSONCodec
from x.exceptions import Registry
from x.net import host_port

# A Core that sends no keep-alives gets WebSocket pings in their place. The timeout is
# long because websockets stops reading pongs while a paused reader's queue is full.
_PING_INTERVAL = 30
_PING_TIMEOUT = 180
_CONNECT_TIMEOUT = TimeSpan.SECOND * 5
_STREAM_OPEN_TIMEOUT = TimeSpan.SECOND * 10
# Probes a connection with no traffic for a minute, and ends it two minutes later when
# nothing answers. Else a request with no read timeout waits forever on a dead network.
# Each platform has only some of the names: macOS calls the idle time TCP_KEEPALIVE.
_TCP_KEEP_ALIVE = (
    ("TCP_KEEPIDLE", 60),
    ("TCP_KEEPALIVE", 60),
    ("TCP_KEEPINTVL", 30),
    ("TCP_KEEPCNT", 4),
)
# The shortest keep-alive interval that the Core accepts.
_MIN_KEEP_ALIVE = TimeSpan.SECOND
# The first OpenSSL release that offers the hybrid X25519MLKEM768 key exchange group.
_MIN_POST_QUANTUM_OPENSSL = (3, 5)
# The first Python release that can choose the key exchange groups of a context.
_MIN_GROUPS_PYTHON = (3, 15)
# The OpenSSL defaults, then the ML-KEM-1024 groups that a Core in cnsa2 mode accepts.
# The defaults keep their order and key shares, so only a cnsa2 Core costs a round trip.
_GROUPS = "DEFAULT:?SecP384r1MLKEM1024:?MLKEM1024"
# The type of the supported_groups extension of a ClientHello.
_SUPPORTED_GROUPS = 10
# The alerts that a Core sends when the client offers none of its groups.
_HANDSHAKE_FAILURES = {"SSLV3_ALERT_HANDSHAKE_FAILURE", "TLS_ALERT_HANDSHAKE_FAILURE"}


class PostQuantumTLSWarning(UserWarning):
    """Warns that the OpenSSL of this Python build cannot use post-quantum key exchange
    with the Core."""


def _format_openssl(version: tuple[int, ...]) -> str:
    """Formats an ssl.OPENSSL_VERSION_INFO. OpenSSL 3 and later keep the patch number in
    the fourth field, and the third is always 0."""
    major, minor, fix, patch = version[:4]
    return f"{major}.{minor}.{patch if major >= 3 else fix}"


# The cache warns once per process. The default warning filter cannot, because a change
# to the warning filters clears its record of the warnings it showed.
@functools.cache
def _warn_post_quantum(openssl_version: tuple[int, ...]) -> None:
    if openssl_version[:2] >= _MIN_POST_QUANTUM_OPENSSL:
        return
    found = _format_openssl(openssl_version)
    warnings.warn(
        "Post-quantum key exchange with the Core is not available. This Python "
        f"links OpenSSL {found}, and the X25519MLKEM768 key exchange needs OpenSSL "
        "3.5 or later, so the connection uses only classical key exchange. Use a "
        "Python build that links OpenSSL 3.5 or later, such as python.org Python "
        "3.13.16+ or 3.14.6+.",
        PostQuantumTLSWarning,
        stacklevel=1,
    )


def _cnsa2_gap(
    python_version: tuple[int, ...],
    openssl_version: tuple[int, ...],
    groups_configured: Callable[[], bool],
) -> str | None:
    """Returns why the client does not offer the groups of a Core in cnsa2 mode, and
    what to do, or None when it offers them."""
    if openssl_version[:2] < _MIN_POST_QUANTUM_OPENSSL:
        found = _format_openssl(openssl_version)
        return (
            f"this Python links OpenSSL {found}, which has no ML-KEM groups. Use a "
            "Python build that links OpenSSL 3.5 or later"
        )
    if python_version[:2] < _MIN_GROUPS_PYTHON:
        found = ".".join(str(v) for v in python_version[:3])
        return (
            f"Python {found} cannot choose TLS key exchange groups. Use Python 3.15 or "
            "later, or add the groups in an OpenSSL configuration file"
        )
    if groups_configured():
        return (
            "an OpenSSL configuration sets the TLS key exchange groups. Add "
            "SecP384r1MLKEM1024 or MLKEM1024 to its Groups"
        )
    return None


def _offered_groups(ctx: ssl.SSLContext) -> bytes:
    """Returns the supported_groups extension of the ClientHello that ctx sends."""
    out = ssl.MemoryBIO()
    tls = ctx.wrap_bio(ssl.MemoryBIO(), out, server_hostname="localhost")
    with contextlib.suppress(ssl.SSLWantReadError):
        tls.do_handshake()
    hello = out.read()
    # Skips the record and handshake headers, the version, the random, the session
    # ID, the cipher suites, and the compression methods.
    i = 5 + 4 + 2 + 32
    i += 1 + hello[i]
    i += 2 + int.from_bytes(hello[i : i + 2])
    i += 1 + hello[i]
    end = i + 2 + int.from_bytes(hello[i : i + 2])
    i += 2
    while i < end:
        kind = int.from_bytes(hello[i : i + 2])
        size = int.from_bytes(hello[i + 2 : i + 4])
        if kind == _SUPPORTED_GROUPS:
            return hello[i + 4 : i + 4 + size]
        i += 4 + size
    return b""


@functools.cache
def _groups_configured() -> bool:
    """Reports whether an OpenSSL configuration, such as a system crypto policy, sets
    the key exchange groups of a new context."""
    if sys.version_info >= (3, 15):
        builtin = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        builtin.set_groups("DEFAULT")
        configured = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        return _offered_groups(configured) != _offered_groups(builtin)
    return False


def _offer_groups(ctx: ssl.SSLContext) -> None:
    """Adds the CNSA 2.0 groups to the OpenSSL defaults of ctx."""
    if sys.version_info >= (3, 15):
        # truststore does not pass set_groups to the context that it wraps.
        inner = ctx._ctx if isinstance(ctx, truststore.SSLContext) else ctx
        inner.set_groups(_GROUPS)


def _handshake_refused(e: BaseException | None) -> bool:
    """Reports whether e, or an error that caused it, is a handshake failure alert."""
    while e is not None:
        if isinstance(e, ssl.SSLError):
            return getattr(e, "reason", None) in _HANDSHAKE_FAILURES
        e = e.reason if isinstance(e, MaxRetryError) else e.__cause__ or e.__context__
    return False


def _cnsa2_message(e: BaseException, gap: str) -> str:
    return (
        f"{e}. The Core may accept only the CNSA 2.0 key exchange groups "
        f"SecP384r1MLKEM1024 and MLKEM1024, and {gap}."
    )


def _cnsa2_middleware(gap: str) -> Middleware:
    """Names the missing CNSA 2.0 groups in the error of a refused handshake."""

    def middleware(ctx: Context, next_: Next) -> Context:
        try:
            return next_(ctx)
        except Exception as e:
            if not _handshake_refused(e):
                raise
            raise Unreachable(target=ctx.target, message=_cnsa2_message(e, gap)) from e

    return middleware


def _async_cnsa2_middleware(gap: str) -> AsyncMiddleware:
    """Names the missing CNSA 2.0 groups in the error of a refused handshake."""

    async def middleware(ctx: Context, next_: AsyncNext) -> Context:
        try:
            return await next_(ctx)
        except Exception as e:
            if not _handshake_refused(e):
                raise
            raise Unreachable(target=ctx.target, message=_cnsa2_message(e, gap)) from e

    return middleware


def _unreachable_middleware(url: URL) -> Middleware:
    """Names the Core in each Unreachable that a unary request raises, ahead of the
    cause."""
    prefix = f"Cannot reach Core at {host_port(url.host, url.port)}"

    def middleware(ctx: Context, next_: Next) -> Context:
        try:
            return next_(ctx)
        except Unreachable as e:
            raise Unreachable(target=e.target, message=f"{prefix}: {e}") from e

    return middleware


# The wait before each retry of a connection that did not open, as in the TypeScript
# client.
_CONNECT_INTERVAL = TimeSpan.SECOND


def _socket_options() -> list[tuple[int, int, int]]:
    """Returns the options of each HTTP connection."""
    return [
        *HTTPConnection.default_socket_options,
        (socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1),
        *(
            (socket.IPPROTO_TCP, getattr(socket, name), value)
            for name, value in _TCP_KEEP_ALIVE
            if hasattr(socket, name)
        ),
    ]


class _ConnectRetry(Retry):
    """Retries only a connection that did not open, so the Core never received the
    request. Waits _CONNECT_INTERVAL through sleep before each retry, because the
    backoff of urllib3 does not wait before the first one."""

    def __init__(self, *, sleep: Callable[[float], None], **kwargs: Any) -> None:
        # urllib3 sends a POST again after an SSL or proxy failure, which can come
        # after the Core received the request.
        super().__init__(**{"other": 0, **kwargs})
        self._sleep = sleep

    @override
    def new(self, **kw: Any) -> Self:
        return super().new(sleep=self._sleep, **kw)

    @override
    def sleep(self, response: BaseHTTPResponse | None = None) -> None:
        self._sleep(_CONNECT_INTERVAL.seconds)


def _connect_retried(e: BaseException) -> bool:
    """Reports whether e comes from a connection that urllib3 failed to open after it
    spent its own retries."""
    cause = e.__cause__
    while cause is not None:
        if isinstance(cause, MaxRetryError):
            reason = cause.reason
            if isinstance(reason, ProxyError):
                reason = reason.original_error
            return isinstance(reason, ConnectTimeoutError)
        cause = cause.__cause__
    return False


# How the unary client backs off between the retries of a replayable request.
_REPLAY_BASE_INTERVAL = TimeSpan.MILLISECOND * 100
_REPLAY_SCALE = 2
_REPLAY_MAX_INTERVAL = TimeSpan.SECOND


class _ReplayingUnaryClient(UnaryClient):
    """Sends a request again after a transport error, or while an earlier send of a
    keyed create still runs, when replayable allows its target, up to max_retries
    times, on a doubling backoff of at most a second that sleep waits out."""

    def __init__(
        self,
        base: UnaryClient,
        replayable: Callable[[str, dict[str, str] | None], bool],
        max_retries: int,
        sleep: Callable[[float], None],
    ) -> None:
        self._base = base
        self._replayable = replayable
        self._max_retries = max_retries
        self._sleep = sleep

    @override
    def use(self, *middleware: Middleware) -> None:
        self._base.use(*middleware)

    @override
    def send[RQ: BaseModel, RS: BaseModel](
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        interval = _REPLAY_BASE_INTERVAL
        retries = 0
        while True:
            try:
                return self._base.send(target, req, res_t, params=params)
            except (Unreachable, FreighterTimeout, Interrupted, InProgressError) as e:
                if (
                    retries >= self._max_retries
                    or _connect_retried(e)
                    or not self._replayable(target, params)
                ):
                    raise
            retries += 1
            self._sleep(interval.seconds)
            interval = min(TimeSpan(interval * _REPLAY_SCALE), _REPLAY_MAX_INTERVAL)


class Transport:
    url: URL
    stream: WebsocketClient
    stream_async: AsyncWebsocketClient
    unary: UnaryClient
    unary_no_retry: UnaryClient
    """Sends each request once, over the connections of unary."""
    file_transport: FileTransport
    no_read_timeout: HTTPClient
    """Waits for each response with no limit, over the connections of unary. It never
    sends a request again that the Core may have received."""

    def __init__(
        self,
        *,
        url: URL,
        instrumentation: Instrumentation,
        registry: Registry,
        secure: bool = False,
        open_timeout: CrudeTimeSpan | None = None,
        read_timeout: CrudeTimeSpan = TimeSpan.SECOND * 5,
        keep_alive: CrudeTimeSpan = TimeSpan.SECOND * 5,
        keep_alive_timeout: CrudeTimeSpan | None = None,
        max_retries: int = 3,
        ca_cert: str | None = None,
        openssl_version: tuple[int, ...] = ssl.OPENSSL_VERSION_INFO,
        python_version: tuple[int, ...] = sys.version_info[:3],
        replayable: Callable[[str, dict[str, str] | None], bool] = (
            lambda _target, _params: False
        ),
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        """
        :param registry: Decodes the errors that the Core returns.
        :param secure: Whether to use TLS. The client then verifies the Core's
            certificate against only ca_cert, or against the operating system
            certificate store when ca_cert is None.
        :param open_timeout: The time to wait for a connection, and from the dial of a
            stream until the Core accepts it. A stream that takes longer raises
            TimeoutError. The time that the Core then takes to set up a writer, a
            streamer, or an iterator has no limit. None is 5 seconds for a connection
            and 10 seconds for a stream. A bare number is seconds.
        :param read_timeout: The time to wait for a response. A bare number is seconds.
        :param keep_alive: The time between the keep-alives that the Core sends on each
            stream. Zero asks for none, and a nonzero time must be at least one second.
            A bare number is seconds.
        :param keep_alive_timeout: The time after the Core sent its last keep-alive at
            which a stream read raises Unreachable. None is three keep-alive intervals,
            and zero sets no limit. The timeout must cover one message part (1 MiB by
            default), and the data that the link buffers, on the slowest link. A bare
            number is seconds.
        :param max_retries: How many times to retry a request that fails to reach the
            Core. When the connection does not open, the client waits one second before
            each retry. Zero turns retries off.
        :param ca_cert: The path to a PEM file of CA certificates that sign the Core's
            certificate.
        :param replayable: Reports whether a unary request to a target is safe to send
            again after the Core may have received it. The unary client then retries
            it up to max_retries times. Defaults to allowing none.
        :param sleep: Waits before each retry, in seconds.
        :param openssl_version: The version of the OpenSSL that Python links. When
            secure is True and the version is before 3.5, the client warns once per
            process with a PostQuantumTLSWarning, because it cannot use post-quantum
            key exchange. The client offers the CNSA 2.0 groups SecP384r1MLKEM1024 and
            MLKEM1024 with Python 3.15 or later and OpenSSL 3.5 or later, unless an
            OpenSSL configuration sets the groups. Else a refused handshake raises an
            Unreachable that names the missing groups.
        :param python_version: The version of Python.
        :raises ValueError: If ca_cert is set and secure is False, if keep_alive is
            under one second but not zero, or if keep_alive_timeout is not longer than a
            nonzero keep_alive.
        """
        if ca_cert is not None and not secure:
            raise ValueError("ca_cert requires TLS, so insecure must be False")
        connect_timeout, stream_open_timeout = (
            (_CONNECT_TIMEOUT, _STREAM_OPEN_TIMEOUT)
            if open_timeout is None
            else (TimeSpan.from_seconds(open_timeout),) * 2
        )
        read_timeout = TimeSpan.from_seconds(read_timeout)
        interval = TimeSpan.from_seconds(keep_alive)
        if TimeSpan(0) < interval < _MIN_KEEP_ALIVE:
            raise ValueError(
                f"keep_alive {interval} must be zero or at least {_MIN_KEEP_ALIVE}"
            )
        stream_keep_alive = KeepAlive(
            interval=interval.seconds,
            timeout=TimeSpan.to_seconds(keep_alive_timeout),
        )
        ssl_context: ssl.SSLContext | None = None
        if ca_cert is not None:
            ssl_context = ssl.create_default_context(cafile=ca_cert)
        elif secure:
            ssl_context = truststore.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        gap: str | None = None
        if ssl_context is not None:
            _warn_post_quantum(openssl_version)
            gap = _cnsa2_gap(python_version, openssl_version, _groups_configured)
            if gap is None:
                _offer_groups(ssl_context)
        self.url = url.child("/api/v1/")
        codec = JSONCodec()
        max_message_size = 5 * 1024 * 1024
        ws_options: dict[str, Any] = {
            "open_timeout": stream_open_timeout.seconds,
            "close_timeout": read_timeout.seconds,
            "ping_interval": _PING_INTERVAL,
            "ping_timeout": _PING_TIMEOUT,
        }
        self.stream = WebsocketClient(
            encoder=codec,
            registry=registry,
            base_url=self.url,
            max_message_size=max_message_size,
            ssl_context=ssl_context,
            keep_alive=stream_keep_alive,
            **ws_options,
        )
        self.stream_async = AsyncWebsocketClient(
            encoder=codec,
            registry=registry,
            base_url=self.url,
            max_message_size=max_message_size,
            ssl_context=ssl_context,
            keep_alive=stream_keep_alive,
            **ws_options,
        )
        http = HTTPClient(
            url=self.url,
            codec=codec,
            registry=registry,
            ssl_context=ssl_context,
            timeout=Timeout(connect=connect_timeout.seconds, read=read_timeout.seconds),
            retries=_ConnectRetry(total=max_retries, sleep=sleep),
            socket_options=_socket_options(),
        )
        self.unary = _ReplayingUnaryClient(http, replayable, max_retries, sleep)
        self.file_transport = http
        self.unary.use(_unreachable_middleware(url))
        self.unary_no_retry = http.no_retry()
        self.no_read_timeout = http.with_timeout(
            Timeout(connect=connect_timeout.seconds, read=None)
        )
        if gap is not None:
            self.use(_cnsa2_middleware(gap))
            self.use_async(_async_cnsa2_middleware(gap))
        self.use(instrumentation_middleware(instrumentation))
        self.use_async(async_instrumentation_middleware(instrumentation))

    def use(self, *middleware: Middleware) -> None:
        self.unary.use(*middleware)
        self.unary_no_retry.use(*middleware)
        self.no_read_timeout.use(*middleware)
        self.stream.use(*middleware)

    def use_async(self, *middleware: AsyncMiddleware) -> None:
        self.stream_async.use(*middleware)


class _BatchEntry(BaseModel):
    endpoint: str
    payload: SerializeAsAny[BaseModel]


class _BatchRequest(BaseModel):
    requests: list[_BatchEntry]


def send_batch(
    client: UnaryClient, endpoint: str, payloads: Sequence[BaseModel]
) -> None:
    """Sends one request to endpoint for each payload, in order, in one transaction.
    The first failure fails the batch, and nothing commits.

    :param client: The client to send the batch with.
    :param endpoint: The endpoint of each request, such as ``/user/dispatch``.
    :param payloads: The payload of each request.
    :raises ValidationError: If the batch does not accept the endpoint, or if a
        request is invalid.
    """
    send_requests(client, [(endpoint, p) for p in payloads])


def send_requests(
    client: UnaryClient, requests: Sequence[tuple[str, BaseModel]]
) -> None:
    """Sends each request to its endpoint, in order, in one transaction. The first
    failure fails the batch, and nothing commits.

    :param client: The client to send the batch with.
    :param requests: The endpoint and payload of each request.
    :raises ValidationError: If the batch does not accept an endpoint, or if a request
        is invalid.
    """
    entries = [_BatchEntry(endpoint=e, payload=p) for e, p in requests]
    client.send("/batch", _BatchRequest(requests=entries), Empty)
