#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import copy
import io
import json
import os
import pathlib
import ssl
from collections.abc import Generator, Iterable, Iterator, Mapping
from contextlib import contextmanager
from typing import IO, Any, Self
from urllib.parse import unquote, urlencode, urlsplit

from urllib3 import (
    PoolManager,
    ProxyManager,
    Retry,
    Timeout as PoolTimeout,
    make_headers,
)
from urllib3.exceptions import MaxRetryError, ProtocolError, ReadTimeoutError
from urllib3.response import BaseHTTPResponse

from freighter.context import Context
from freighter.exceptions import (
    HTTPStatusError,
    ReceiveOverflow,
    RequestTooLarge,
    RequiresTLS,
    Timeout,
    Unreachable,
)
from freighter.proxy import resolve
from freighter.transport import RQ, RS, MiddlewareCollector
from freighter.url import URL
from x.codec import Codec
from x.exceptions import ExceptionPayload, Registry
from x.fs import FilePath, stream_to_file
from x.net import host_port

REQUEST_SIZE_LIMIT = 4 << 20
"""The largest request body in bytes that an HTTPClient sends: the default request
size limit of the Core's router. A body that is not bytes or a file goes out
unchecked."""

RESPONSE_SIZE_LIMIT = 512 << 20
"""The largest response body in bytes that an HTTPClient reads into memory by default.
It is the limit of the TypeScript client. A download or a stream has no limit."""

_CONTENT_TOO_LARGE = 413
_READ_SIZE = 1 << 20


def _body_size(body: bytes | IO[bytes] | Iterable[bytes] | None) -> int | None:
    """Returns the size in bytes of what is left of body, or None when it is not bytes
    or a file."""
    if body is None:
        return 0
    if isinstance(body, bytes):
        return len(body)
    if not isinstance(body, io.IOBase):
        return None
    try:
        return os.fstat(body.fileno()).st_size - body.tell()
    except OSError:
        return None


_FILE_CONTENT_TYPES: dict[str, str] = {
    "json": "application/json",
    "csv": "text/csv",
    "tdms": "application/x-tdms",
    "zip": "application/zip",
}


def _file_content_type(path: FilePath) -> str:
    """:returns: the wire content type negotiated for path's extension.

    :raises ValueError: if the extension has no registered content type.
    """
    ext = pathlib.Path(os.fspath(path)).suffix.lstrip(".").lower()
    content_type = _FILE_CONTENT_TYPES.get(ext)
    if content_type is None:
        raise ValueError(
            f"no content type registered for file extension {ext!r} "
            f"(path: {os.fspath(path)!r})"
        )
    return content_type


class HTTPClient(MiddlewareCollector):
    """
    HTTPClient is a urllib3-backed transport implementing UnaryClient and FileTransport.

    A single codec encodes and decodes the typed request and response payloads. The
    Content-Type and Accept headers for a streamed file body are derived from the file
    path's extension at call time — the body is streamed verbatim, so the client never
    (de)serializes the file and supports any on-disk format the server understands.

    - send: typed request, typed response, both via the codec (UnaryClient).
    - upload: a file path as the request body, with the Content-Type that the caller
      gives or one derived from the path extension, and a typed response decoded via
      the codec. Bytes are streamed from disk in fixed-size blocks so the full body is
      never held in memory (FileTransport).
    - download: a typed request encoded via the codec, with the response streamed
      directly into a destination file path whose extension drives the Accept header
      (FileTransport).
    - stream: the same request, with the response body handed back in chunks instead of
      written to disk, and the Accept header given by the caller (FileTransport).
    """

    _pool: PoolManager
    _endpoint: URL
    _codec: Codec
    _registry: Registry
    _retries: Retry | None
    _timeout: PoolTimeout | float
    _response_size_limit: int

    def __init__(
        self,
        *,
        url: URL,
        codec: Codec,
        registry: Registry,
        ssl_context: ssl.SSLContext | None = None,
        timeout: PoolTimeout | float | None = None,
        response_size_limit: int = RESPONSE_SIZE_LIMIT,
        **kwargs: Any,
    ) -> None:
        """
        :param url: The base URL for the client.
        :param codec: The codec used to encode and decode typed request and response
            payloads.
        :param registry: Decodes the errors that the server returns.
        :param ssl_context: The TLS context that verifies the server. The client uses
            HTTPS when set and plain HTTP when None.
        :param timeout: Limits each request. None is the default of the socket module,
            which sets no limit.
        :param response_size_limit: The largest response body in bytes, after
            decompression, that the client reads into memory. A larger one raises
            ReceiveOverflow. A download or a stream has no limit.

        The client connects through the proxy that freighter.proxy.resolve picks for
        url, and sends the credentials in the proxy URL.
        """
        super().__init__()
        self._endpoint = url.replace(
            protocol="http" if ssl_context is None else "https"
        )
        self._codec = codec
        self._registry = registry
        self._retries = None
        self._timeout = PoolTimeout() if timeout is None else timeout
        self._response_size_limit = response_size_limit
        proxy = resolve(url, secure=ssl_context is not None)
        if proxy is None:
            self._pool = PoolManager(ssl_context=ssl_context, **kwargs)
            return
        # urllib3 ignores credentials in the proxy URL.
        parsed = urlsplit(proxy)
        proxy_headers = (
            None
            if parsed.username is None
            else make_headers(
                proxy_basic_auth=f"{unquote(parsed.username)}:"
                f"{unquote(parsed.password or '')}"
            )
        )
        self._pool = ProxyManager(
            proxy, proxy_headers=proxy_headers, ssl_context=ssl_context, **kwargs
        )

    def no_retry(self) -> Self:
        """Returns a client that sends each request once, over the connections of this
        client. It starts with the middleware of this client, and later calls to use
        change only the client they are made on."""
        client = self._copy()
        client._retries = Retry(total=0, raise_on_redirect=False)
        return client

    def with_timeout(self, timeout: PoolTimeout) -> Self:
        """Returns a client that limits each request with timeout, over the connections
        of this client. It starts with the middleware of this client, and later calls to
        use change only the client they are made on."""
        client = self._copy()
        client._timeout = timeout
        return client

    def _copy(self) -> Self:
        client = copy.copy(self)
        client._middleware = self._middleware.copy()
        return client

    def send(
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        """Implements the UnaryClient protocol — typed request, typed response."""
        return self._typed_response_request(
            target=target,
            body=self._codec.encode(req),
            content_type=self._codec.content_type(),
            res_t=res_t,
            ctx_params=params,
        )

    def upload(
        self,
        target: str,
        req: FilePath,
        res_t: type[RS],
        *,
        params: Mapping[str, object] | None = None,
        content_type: str | None = None,
    ) -> RS:
        """
        Streams the file at req to target and decodes the response into res_t. The file
        object is handed to urllib3 as the request body and read in fixed-size blocks,
        so the full body never has to fit in memory. The Content-Type is content_type,
        or for None the one derived from the file path's extension, while the typed
        response is decoded via the codec — the two need not agree. Params carry
        per-transfer metadata out-of-band, JSON-encoded onto a single
        freighterctx-prefixed query parameter, since the body is the raw file bytes;
        the file's base name always travels as the file_name key.

        Retries are disabled for uploads because an upload mutates server state and is
        not assumed to be idempotent: a transient failure that occurs after the server
        has begun applying the import could replay it on retry and double-apply the
        data. (urllib3 would in fact rewind the seekable file body and resend the full
        request via set_file_position/rewind_body, so the stream itself is replayable;
        the concern is request semantics, not the body.) A failed upload surfaces to the
        caller instead, leaving the retry decision to the caller.
        """
        all_params: dict[str, object] = {"file_name": os.path.basename(os.fspath(req))}
        if params is not None:
            all_params.update(params)
        if content_type is None:
            content_type = _file_content_type(req)
        with open(req, "rb") as f:
            return self._typed_response_request(
                target=target,
                body=f,
                content_type=content_type,
                res_t=res_t,
                retries=Retry(total=0, raise_on_redirect=False),
                params={"params": json.dumps(all_params)},
            )

    def download(self, target: str, req: RQ, *, dest: FilePath) -> None:
        """
        Sends req to target and streams the response body directly into dest, without
        buffering the full body in memory; the Accept header is derived from the dest
        path's extension (e.g. a .json destination requests application/json), while the
        typed request is encoded via the codec.

        The body is streamed into a temporary file alongside dest and atomically renamed
        into place on success, so dest only ever holds the previous contents or the
        complete new contents — a mid-stream failure leaves any existing dest untouched.
        An empty response body is rejected as an error rather than written as a
        zero-byte file, so dest is left untouched in that case too.
        """
        with self.stream(target, req, accept=_file_content_type(dest)) as body:
            stream_to_file(body, dest, allow_empty=False)

    @contextmanager
    def stream(
        self, target: str, req: RQ, *, accept: str
    ) -> Generator[Iterator[bytes]]:
        """
        Sends req to target and returns a context manager over the response body, in
        chunks as they arrive. accept drives the encoding the server picks for the body.

        The request is issued on entering the context, so a transport failure or a
        server error raises from the with statement rather than from the iterator.
        Leaving the context releases the connection, whether or not the body was read.
        """
        url = self._build_url(target)
        res_container: list[BaseHTTPResponse | None] = [None]

        def finalizer(ctx: Context) -> Context:
            http_res, _, out_ctx = self._request(
                ctx,
                url=url,
                content_type=self._codec.content_type(),
                accept=accept,
                body=self._codec.encode(req),
                stream=True,
            )
            res_container[0] = http_res
            return out_ctx

        in_ctx = Context(protocol=self._endpoint.protocol, target=url, role="client")
        try:
            self.exec(in_ctx, finalizer=finalizer)
            http_res = res_container[0]
            assert http_res is not None
            yield http_res.stream()
        finally:
            if (res := res_container[0]) is not None:
                # Closing drops a connection that still holds unread body bytes. A read
                # to the end has already returned the connection to the pool.
                res.close()
                res.release_conn()

    def _build_url(self, target: str, params: dict[str, str] | None = None) -> str:
        url = self._endpoint.child(target).stringify()
        if params is None or len(params) == 0:
            return url
        prefixed = {f"freighterctx{k}": v for k, v in params.items()}
        return f"{url}?{urlencode(prefixed)}"

    def _typed_response_request(
        self,
        target: str,
        body: bytes | IO[bytes] | Iterable[bytes] | None,
        content_type: str,
        res_t: type[RS],
        retries: Retry | None = None,
        params: dict[str, str] | None = None,
        ctx_params: dict[str, str] | None = None,
    ) -> RS:
        url = self._build_url(target, params)
        in_ctx = Context(protocol=self._endpoint.protocol, target=url, role="client")
        if ctx_params is not None:
            in_ctx.params.update(ctx_params)
        res_container: list[RS | None] = [None]

        def finalizer(ctx: Context) -> Context:
            _, data, out_ctx = self._request(
                ctx,
                url=url,
                content_type=content_type,
                accept=self._codec.content_type(),
                body=body,
                stream=False,
                retries=retries,
            )
            if len(data) == 0:
                raise ValueError(f"expected a non-empty response body from {url!r}")
            res_container[0] = self._codec.decode(data, res_t)
            return out_ctx

        self.exec(in_ctx, finalizer=finalizer)
        res = res_container[0]
        assert res is not None
        return res

    def _request(
        self,
        ctx: Context,
        url: str,
        content_type: str,
        accept: str,
        body: bytes | IO[bytes] | Iterable[bytes] | None,
        stream: bool,
        retries: Retry | None = None,
    ) -> tuple[BaseHTTPResponse, bytes, Context]:
        """Issues a POST to url and returns the response, its body, and an outgoing
        context.

        Raises Timeout when no response arrives in time, RequiresTLS when a client
        without TLS fails on a redirect to HTTPS, Unreachable on another transport
        failure, ReceiveOverflow on a body larger than the client reads, and
        the decoded server error on a non-2xx status. When stream is True, the body of a
        success is unread and returned empty, and the caller owns release_conn. A
        retries value of None defers to the client, then to
        the pool default; pass Retry(total=0, raise_on_redirect=False) to disable
        retries. Never pass False:
        urllib3 then raises the raw connection error instead of MaxRetryError.
        """
        size = _body_size(body)
        if size is not None and size > REQUEST_SIZE_LIMIT:
            raise RequestTooLarge(
                f"[freighter] the request to {url} has {size} bytes, and the client "
                f"sends at most {REQUEST_SIZE_LIMIT}",
                size,
                REQUEST_SIZE_LIMIT,
            )
        out_ctx = Context(protocol=self._endpoint.protocol, target=url, role="client")
        headers = {"Content-Type": content_type, "Accept": accept, **ctx.params}
        try:
            http_res = self._pool.request(
                method="POST",
                url=url,
                headers=headers,
                body=body,
                preload_content=False,
                retries=self._retries if retries is None else retries,
                timeout=self._timeout,
            )
            ok = 200 <= http_res.status < 300
            data = b"" if ok and stream else self._read(http_res, url)
        except MaxRetryError as e:
            # The pool that failed is the one of the last redirect. A pool to an HTTPS
            # proxy also has this scheme, but there the URL still names the http target.
            if (
                not self._secure
                and e.pool.scheme == "https"
                and not (e.url or "").startswith("http:")
            ):
                raise self._requires_tls(url) from e
            raise Unreachable(target=url, message=str(e.reason or "Unreachable")) from e
        # urllib3 never retries a read error on a POST, so it raises it unwrapped.
        except ReadTimeoutError as e:
            raise Timeout(str(e)) from e
        except ProtocolError as e:
            raise Unreachable(target=url, message=str(e)) from e
        out_ctx.params = http_res.headers
        if ok:
            return http_res, data, out_ctx
        if location := http_res.get_redirect_location():
            if not self._secure and location.startswith("https:"):
                raise self._requires_tls(url)
            raise Unreachable(target=url, message="too many redirects")
        if http_res.status == _CONTENT_TOO_LARGE:
            raise RequestTooLarge(
                f"[freighter] {url} refused the request as too large: HTTP 413"
            )
        status = HTTPStatusError(
            f"[freighter] HTTP {http_res.status} from {url}: {http_res.reason}",
            http_res.status,
        )
        try:
            decoded = self._registry.decode(self._codec.decode(data, ExceptionPayload))
        except Exception as e:
            raise status from e
        raise status if decoded is None else decoded

    @property
    def _secure(self) -> bool:
        return self._endpoint.protocol == "https"

    def _requires_tls(self, url: str) -> RequiresTLS:
        address = host_port(self._endpoint.host, self._endpoint.port)
        return RequiresTLS(target=url, message=f"{address} uses TLS")

    def _read(self, http_res: BaseHTTPResponse, url: str) -> bytes:
        """Returns the whole body of http_res and releases its connection."""
        chunks: list[bytes] = []
        size = 0
        try:
            for chunk in http_res.stream(_READ_SIZE):
                size += len(chunk)
                if size > self._response_size_limit:
                    raise ReceiveOverflow(
                        f"[freighter] the response from {url} has more than "
                        f"{self._response_size_limit} bytes, the most that the client "
                        "reads"
                    )
                chunks.append(chunk)
        except BaseException:
            # The connection still holds unread body bytes.
            http_res.close()
            raise
        finally:
            http_res.release_conn()
        return b"".join(chunks)
