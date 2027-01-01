#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import itertools
import json
import socket
import ssl
import struct
import threading
import time
import uuid
import warnings
from collections.abc import Callable, Generator, Iterator
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import override

import pytest
from urllib3 import Retry, Timeout
from urllib3.exceptions import ProtocolError
from urllib3.response import BaseHTTPResponse

import freighter
from freighter import URL
from freighter.context import Context
from freighter.http import HTTPClient
from freighter.transport import Middleware, Next
from x.codec import JSONCodec

from .interface import Error, Message, create_http_client


@pytest.fixture
def client(endpoint: URL) -> HTTPClient:
    return create_http_client(endpoint.child("unary"))


class TestConstruction:
    def test_url_unchanged(self, endpoint: URL) -> None:
        """Should not change the protocol of the URL passed by the caller."""
        create_http_client(endpoint, ssl_context=ssl.create_default_context())
        assert endpoint.protocol == ""

    def test_warning_filters_unchanged(self, endpoint: URL) -> None:
        """Should not change the process warning filters."""
        before = list(warnings.filters)
        create_http_client(endpoint)
        assert warnings.filters == before


@pytest.fixture
def closed_url(host: str) -> URL:
    """The URL of a closed local port."""
    with socket.socket() as sock:
        sock.bind((host, 0))
        return URL(host=host, port=sock.getsockname()[1])


@pytest.fixture
def unreachable_client(closed_url: URL) -> HTTPClient:
    """A client whose endpoint is a closed local port."""
    return create_http_client(closed_url)


class TestUnreachable:
    def test_send(self, unreachable_client: HTTPClient) -> None:
        """Should raise Unreachable with the reason the connection failed."""
        with pytest.raises(freighter.Unreachable) as exc:
            unreachable_client.send("/echo", Message(id=1, message="hello"), Message)
        assert "Failed to establish a new connection" in str(exc.value)

    def test_upload(self, unreachable_client: HTTPClient, tmp_path: Path) -> None:
        """Should raise Unreachable when an upload cannot connect."""
        path = tmp_path / "in.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="hello")))
        with pytest.raises(freighter.Unreachable):
            unreachable_client.upload("/echo", path, Message)


class TestNoRetry:
    def test_sends_once(self, closed_url: URL) -> None:
        """Should send a refused request once, and leave the retries of the parent."""
        retries = 0

        class CountingRetry(Retry):
            @override
            def sleep(self, response: BaseHTTPResponse | None = None) -> None:
                nonlocal retries
                retries += 1

        parent = create_http_client(closed_url, retries=CountingRetry(total=2))
        with pytest.raises(freighter.Unreachable):
            parent.no_retry().send("/echo", Message(id=1, message="hello"), Message)
        assert retries == 0
        with pytest.raises(freighter.Unreachable):
            parent.send("/echo", Message(id=1, message="hello"), Message)
        assert retries == 2

    def test_middleware(self, unreachable_client: HTTPClient) -> None:
        """Should start with the middleware of the parent, then keep the middleware of
        each client apart."""
        calls: list[str] = []

        def record(name: str) -> Middleware:
            def mw(ctx: Context, next_: Next) -> Context:
                calls.append(name)
                return next_(ctx)

            return mw

        def send(client: HTTPClient) -> list[str]:
            calls.clear()
            with pytest.raises(freighter.Unreachable):
                client.send("/echo", Message(id=1, message="hello"), Message)
            return calls.copy()

        unreachable_client.use(record("before"))
        once = unreachable_client.no_retry()
        once.use(record("copy"))
        unreachable_client.use(record("parent"))
        assert send(once) == ["before", "copy"]
        assert send(unreachable_client) == ["before", "parent"]


class TestWithTimeout:
    @pytest.fixture
    def slow_url(self) -> Iterator[URL]:
        """The URL of a server that answers each request after 0.3 s."""

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                body = self.rfile.read(int(self.headers["Content-Length"]))
                time.sleep(0.3)
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            @override
            def log_message(self, *_: object) -> None:
                pass

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, args=(0.01,))
        thread.start()
        yield URL(host="127.0.0.1", port=server.server_address[1])
        server.shutdown()
        thread.join()
        server.server_close()

    def test_limit(self, slow_url: URL) -> None:
        """Should limit only the requests of the new client."""
        message = Message(id=1, message="hello")
        parent = create_http_client(slow_url)
        short = parent.with_timeout(Timeout(read=0.05))
        with pytest.raises(freighter.Timeout):
            short.send("/echo", message, Message)
        assert parent.send("/echo", message, Message) == message

    def test_no_limit(self, slow_url: URL) -> None:
        """Should wait for a response that takes longer than the limit of the parent."""
        message = Message(id=1, message="hello")
        parent = create_http_client(slow_url, timeout=Timeout(read=0.05))
        with pytest.raises(freighter.Timeout):
            parent.send("/echo", message, Message)
        patient = parent.with_timeout(Timeout(read=None))
        assert patient.send("/echo", message, Message) == message


def _reset(conn: socket.socket) -> None:
    """Closes conn with a TCP reset instead of an orderly shutdown."""
    conn.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))


def _hang(conn: socket.socket) -> None:
    """Holds conn open until the client gives up and closes it. Reads every byte, as
    a close with unread bytes would send a reset."""
    while conn.recv(1 << 16):
        pass


@pytest.fixture
def broken_server(host: str, request: pytest.FixtureRequest) -> Generator[URL]:
    """A server that reads one request, then applies the parametrized behavior to its
    connection instead of a response."""
    behavior: Callable[[socket.socket], None] = request.param
    listener = socket.create_server((host, 0))

    def serve() -> None:
        conn, _ = listener.accept()
        with conn:
            conn.recv(1 << 16)
            behavior(conn)

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    yield URL(host=host, port=listener.getsockname()[1])
    thread.join(5)
    listener.close()


class TestReadFailure:
    @pytest.mark.parametrize(
        ("broken_server", "error"),
        [(_reset, freighter.Unreachable), (_hang, freighter.Timeout)],
        indirect=["broken_server"],
    )
    def test_send(self, broken_server: URL, error: type[Exception]) -> None:
        """Should raise Unreachable on a reset and Timeout when no response arrives
        in time."""
        client = create_http_client(broken_server, timeout=0.2)
        with pytest.raises(error):
            client.send("/echo", Message(id=1, message="hello"), Message)


@contextmanager
def _answering(host: str, res: bytes) -> Generator[tuple[URL, list[int]]]:
    """Serves res for each request once it reads the whole request. The list counts
    the requests it receives."""
    listener = socket.create_server((host, 0))
    # A close does not wake a blocked accept on every OS, so the server polls a stop
    # flag between accepts.
    listener.settimeout(0.1)
    stopped = threading.Event()
    received: list[int] = []

    def serve() -> None:
        while not stopped.is_set():
            try:
                conn, _ = listener.accept()
            except TimeoutError:
                continue
            # Windows resets a connection that closes with unread data, so the server
            # reads the whole request before it answers.
            with conn, conn.makefile("rb") as req:
                length = 0
                while (line := req.readline()) not in (b"\r\n", b""):
                    name, _, value = line.partition(b":")
                    if name.strip().lower() == b"content-length":
                        length = int(value)
                req.read(length)
                received.append(1)
                conn.sendall(res)

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    try:
        yield URL(host=host, port=listener.getsockname()[1]), received
    finally:
        stopped.set()
        thread.join(5)
        listener.close()


def _bad_request(body: bytes) -> bytes:
    return (
        b"HTTP/1.1 400 Bad Request\r\nContent-Type: application/json\r\n"
        + f"Content-Length: {len(body)}\r\nConnection: close\r\n\r\n".encode()
        + body
    )


@pytest.fixture
def interrupting_server(host: str) -> Generator[tuple[URL, list[int]]]:
    """A server that answers each request with an interrupted error. The list counts
    the requests it receives."""
    body = json.dumps({"type": "freighter.interrupted", "data": "stopped"}).encode()
    with _answering(host, _bad_request(body)) as served:
        yield served


@pytest.fixture
def status_server(host: str, request: pytest.FixtureRequest) -> Generator[URL]:
    """A server that answers each request with the HTTP status of the param and no
    body."""
    status: int = request.param
    res = f"HTTP/1.1 {status} X\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
    with _answering(host, res.encode()) as (url, _):
        yield url


@pytest.mark.parametrize("status_server", [400, 500], indirect=True)
class TestStatus:
    def test_send(self, status_server: URL, request: pytest.FixtureRequest) -> None:
        """Should raise HTTPStatusError with the status of an answer that holds no
        error."""
        client = create_http_client(status_server)
        with pytest.raises(freighter.HTTPStatusError) as exc:
            client.send("/echo", Message(id=1, message="hello"), Message)
        assert exc.value.status == request.node.callspec.params["status_server"]


@pytest.mark.parametrize(
    "body", [b"<html>Bad Request</html>", b"{", b'{"type":"nil","data":""}']
)
def test_bad_request_without_service_error(host: str, body: bytes) -> None:
    """Should keep HTTP 400 when the response carries no service error."""
    with _answering(host, _bad_request(body)) as (url, received):
        client = create_http_client(url)
        with pytest.raises(freighter.HTTPStatusError) as exc:
            client.send("/echo", Message(id=1, message="hello"), Message)
        assert exc.value.status == 400
        assert len(received) == 1


def _redirect(location: str) -> bytes:
    return (
        f"HTTP/1.1 301 Moved Permanently\r\nLocation: {location}\r\n"
        "Content-Length: 0\r\nConnection: close\r\n\r\n"
    ).encode()


type _Derive = Callable[[HTTPClient], HTTPClient]


@pytest.mark.parametrize(
    "derive",
    [
        lambda client: client,
        HTTPClient.no_retry,
        lambda client: client.with_timeout(Timeout(read=None)),
    ],
    ids=["client", "no-retry", "with-timeout"],
)
class TestRedirect:
    """A Core with TLS redirects a plain HTTP request to HTTPS on the same port."""

    def _send(self, url: URL, derive: _Derive) -> None:
        client = derive(create_http_client(url))
        client.send("/echo", Message(id=1, message="hello"), Message)

    def test_to_https(self, host: str, closed_url: URL, derive: _Derive) -> None:
        """Should raise RequiresTLS when the redirect to HTTPS does not get through."""
        location = closed_url.replace(protocol="https").child("/echo").stringify()
        with _answering(host, _redirect(location)) as (url, _):
            with pytest.raises(freighter.RequiresTLS) as exc:
                self._send(url, derive)
        assert str(exc.value) == f"{url.host}:{url.port} uses TLS"

    def test_https_proxy(
        self, closed_url: URL, derive: _Derive, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should raise Unreachable, not RequiresTLS, when an HTTPS proxy is down."""
        for name in ("HTTP_PROXY", "NO_PROXY"):
            monkeypatch.delenv(name, raising=False)
            monkeypatch.delenv(name.lower(), raising=False)
        monkeypatch.setenv("HTTP_PROXY", f"https://{closed_url.host}:{closed_url.port}")
        with pytest.raises(freighter.Unreachable) as exc:
            self._send(URL(host="core.invalid", port=9090), derive)
        assert type(exc.value) is freighter.Unreachable

    def test_upload(
        self, host: str, closed_url: URL, tmp_path: Path, derive: _Derive
    ) -> None:
        """Should raise RequiresTLS for an upload too."""
        path = tmp_path / "file.json"
        path.write_text("{}")
        location = closed_url.replace(protocol="https").child("/echo").stringify()
        with _answering(host, _redirect(location)) as (url, _):
            client = derive(create_http_client(url))
            with pytest.raises(freighter.RequiresTLS):
                client.upload("/echo", path, Message)

    def test_to_http(self, host: str, derive: _Derive) -> None:
        """Should raise Unreachable, not RequiresTLS, for redirects to HTTP."""
        with _answering(host, _redirect("/echo")) as (url, _):
            with pytest.raises(freighter.Unreachable) as exc:
                self._send(url, derive)
        assert type(exc.value) is freighter.Unreachable
        assert str(exc.value) == "too many redirects"


@pytest.mark.parametrize("status_server", [413], indirect=True)
class TestContentTooLarge:
    def test_send(self, status_server: URL) -> None:
        """Should raise RequestTooLarge with no sizes for an HTTP 413."""
        client = create_http_client(status_server)
        with pytest.raises(freighter.RequestTooLarge) as exc:
            client.send("/echo", Message(id=1, message="hello"), Message)
        target = status_server.replace(protocol="http").child("/echo").stringify()
        assert str(exc.value) == (
            f"[freighter] {target} refused the request as too large: HTTP 413"
        )
        assert exc.value.size is None
        assert exc.value.limit is None


class TestContentTooLargeWithError:
    def test_send(self, host: str) -> None:
        """Should raise RequestTooLarge for an HTTP 413 that holds an error, as the
        TypeScript client does."""
        body = b'{"type": "freighter.eof", "data": "too big"}'
        res = (
            b"HTTP/1.1 413 X\r\nContent-Type: application/json\r\n"
            b"Content-Length: " + str(len(body)).encode() + b"\r\n"
            b"Connection: close\r\n\r\n" + body
        )
        with _answering(host, res) as (url, _):
            client = create_http_client(url)
            with pytest.raises(freighter.RequestTooLarge) as exc:
                client.send("/echo", Message(id=1, message="hello"), Message)
        assert exc.value.size is None


def _padded(size: int) -> Message:
    """Returns the message whose JSON body has size bytes."""
    empty = len(JSONCodec().encode(Message(id=1, message="")))
    return Message(id=1, message="a" * (size - empty))


class TestRequestSize:
    @pytest.mark.http
    def test_send_the_limit(self, client: HTTPClient, tmp_path: Path) -> None:
        """Should send a body of exactly REQUEST_SIZE_LIMIT bytes."""
        msg = _padded(freighter.REQUEST_SIZE_LIMIT)
        body = JSONCodec().encode(msg)
        assert len(body) == freighter.REQUEST_SIZE_LIMIT
        assert client.send("/echo", msg, Message) == Message(id=2, message=msg.message)
        path = tmp_path / "file.json"
        path.write_bytes(body)
        res = client.upload("/echo", path, Message)
        assert res == Message(id=2, message=msg.message)

    def test_refuse_one_byte_more(self, host: str, tmp_path: Path) -> None:
        """Should refuse a body one byte larger than REQUEST_SIZE_LIMIT before it
        sends it."""
        size = freighter.REQUEST_SIZE_LIMIT + 1
        msg = _padded(size)
        path = tmp_path / "file.json"
        path.write_bytes(JSONCodec().encode(msg))
        assert path.stat().st_size == size
        res = b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
        with _answering(host, res) as (url, received):
            client = create_http_client(url)
            target = url.replace(protocol="http").child("/echo").stringify()
            sends: list[Callable[[], Message]] = [
                lambda: client.send("/echo", msg, Message),
                lambda: client.upload("/echo", path, Message),
            ]
            for send in sends:
                with pytest.raises(freighter.RequestTooLarge) as exc:
                    send()
                assert str(exc.value).startswith(f"[freighter] the request to {target}")
                assert str(exc.value).endswith(
                    f" has {size} bytes, and the client sends at most "
                    f"{freighter.REQUEST_SIZE_LIMIT}"
                )
                assert exc.value.size == size
                assert exc.value.limit == freighter.REQUEST_SIZE_LIMIT
            assert received == []


class TestInterrupted:
    def test_send(self, interrupting_server: tuple[URL, list[int]]) -> None:
        """Should raise Interrupted without resending the request."""
        url, received = interrupting_server
        client = create_http_client(url)
        with pytest.raises(freighter.Interrupted, match="stopped"):
            client.send("/echo", Message(id=1, message="hello"), Message)
        assert len(received) == 1


@pytest.mark.http
class TestSend:
    def test_echo(self, client: HTTPClient) -> None:
        """Should echo an incremented ID back to the caller."""
        res = client.send("/echo", Message(id=1, message="hello"), Message)
        assert res.id == 2
        assert res.message == "hello"

    def test_middleware(self, client: HTTPClient) -> None:
        dct = {"called": False}

        def mw(md: Context, next: Next) -> Context:
            md.params["Test"] = "test"
            dct["called"] = True
            return next(md)

        client.use(mw)
        res = client.send("/middlewareCheck", Message(id=1, message="hello"), Message)
        assert res.id == 2
        assert res.message == "hello"
        assert dct["called"]

    def test_params(self, client: HTTPClient) -> None:
        """Should send the params of the call as headers, ahead of any middleware."""
        res = client.send(
            "/middlewareCheck",
            Message(id=1, message="hello"),
            Message,
            params={"Test": "test"},
        )
        assert res.id == 2


@pytest.mark.http
class TestUpload:
    def test_json_path_negotiates_application_json(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        path = tmp_path / "in.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="hello")))
        res = client.upload("/echo", path, Message)
        assert res.message == "hello"
        assert res.id == 2

    def test_non_json_extension_raises_value_error(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """Only JSON is supported right now, so a non-JSON extension (e.g. .msgpack) is
        rejected before any request is sent."""
        path = tmp_path / "in.msgpack"
        path.write_bytes(b"anything")
        with pytest.raises(ValueError, match="msgpack"):
            client.upload("/echo", path, Message)

    def test_unsupported_extension_raises_value_error(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """Should reject paths whose extension has no registered codec."""
        path = tmp_path / "in.unknownext"
        path.write_bytes(b"anything")
        with pytest.raises(ValueError, match="unknownext"):
            client.upload("/echo", path, Message)

    def test_large_json_file_streams(self, client: HTTPClient, tmp_path: Path) -> None:
        big = "a" * (1024 * 1024)
        path = tmp_path / "big.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message=big)))
        res = client.upload("/echo", path, Message)
        assert res.message == big

    def test_file_name_key_always_sent(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """The file's base name accompanies every upload as the file_name key of the
        JSON-encoded params param, even when the caller supplies no params."""
        path = tmp_path / "Metrics Log.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="params")))
        res = client.upload("/paramEcho", path, Message)
        assert json.loads(res.message or "") == {"file_name": "Metrics Log.json"}

    def test_params_reach_server(self, client: HTTPClient, tmp_path: Path) -> None:
        """Caller-supplied params travel on the single params param alongside the
        automatic file_name key."""
        path = tmp_path / "Metrics Log.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="params")))
        res = client.upload(
            "/paramEcho", path, Message, params={"project": "project:abc"}
        )
        assert json.loads(res.message or "") == {
            "file_name": "Metrics Log.json",
            "project": "project:abc",
        }

    def test_json_params_reach_server(self, client: HTTPClient, tmp_path: Path) -> None:
        """Params whose values are JSON objects travel with their keys as the caller
        wrote them."""
        path = tmp_path / "in.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="params")))
        params: dict[str, object] = {
            "parent": {"type": "project", "key": "abc"},
            "picks": {"channel:12": "drop", "channel:4294967295": "keep"},
        }
        res = client.upload("/paramEcho", path, Message, params=params)
        assert json.loads(res.message or "") == {"file_name": "in.json", **params}

    def test_caller_file_name_param_wins(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """A caller-supplied file_name key overrides the automatic one derived from
        the path."""
        path = tmp_path / "in.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="params")))
        res = client.upload(
            "/paramEcho", path, Message, params={"file_name": "Override.json"}
        )
        assert json.loads(res.message or "") == {"file_name": "Override.json"}

    def test_params_keys_never_travel_individually(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """Params keys travel only inside the JSON object — never as individual
        request params."""
        path = tmp_path / "in.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message="file_name,project")))
        res = client.upload(
            "/paramEcho", path, Message, params={"project": "project:abc"}
        )
        assert res.message == "|"


@pytest.mark.http
class TestRetries:
    """Exercises retry behavior against the server's /flakyUnavailable endpoint, which
    responds 503 to the first request for a given message and succeeds on every retry. A
    unary send recovers on the retry; an upload opts out of retries because it mutates
    server state and is not assumed idempotent, so the transient failure surfaces rather
    than risking a double-applied import. (The file body itself is seekable and would be
    rewound by urllib3 — the opt-out is about request semantics, not the stream.)

    The client is configured to retry on 503, the conventional transient-failure status.
    The production client (synnax.transport) retries no status codes — only connection
    errors — so a not-found or validation response is never retried.
    """

    @staticmethod
    def _retrying_client(endpoint: URL) -> HTTPClient:
        return create_http_client(
            endpoint.child("unary"),
            retries=Retry(total=2, status_forcelist=[503], allowed_methods=None),
        )

    def test_send_recovers_via_retry(self, endpoint: URL) -> None:
        """A unary send replays its in-memory body and recovers from a transient 503."""
        client = self._retrying_client(endpoint)
        key = f"retry-send-{uuid.uuid4()}"
        res = client.send("/flakyUnavailable", Message(id=1, message=key), Message)
        assert res.id == 2
        assert res.message == key

    def test_upload_surfaces_first_failure(self, endpoint: URL, tmp_path: Path) -> None:
        """An upload disables retries, so the transient 503 surfaces to the caller
        rather than being retried against a non-idempotent server-side import."""
        client = self._retrying_client(endpoint)
        key = f"retry-upload-{uuid.uuid4()}"
        path = tmp_path / "in.json"
        path.write_bytes(JSONCodec().encode(Message(id=1, message=key)))
        with pytest.raises(Error):
            client.upload("/flakyUnavailable", path, Message)


@pytest.mark.http
class TestDownload:
    def test_json_dest_negotiates_application_json(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        out = tmp_path / "out.json"
        client.download("/echo", Message(id=1, message="hello"), dest=out)
        parsed = Message.model_validate_json(out.read_bytes())
        assert parsed.message == "hello"
        assert parsed.id == 2

    def test_non_json_dest_extension_raises_value_error(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """Only JSON is supported right now, so a non-JSON destination (e.g. .msgpack)
        is rejected before any request is sent."""
        out = tmp_path / "out.msgpack"
        with pytest.raises(ValueError, match="msgpack"):
            client.download("/echo", Message(id=1, message="x"), dest=out)

    def test_unsupported_dest_extension_raises_value_error(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """Should reject destinations whose extension has no registered codec."""
        out = tmp_path / "out.unknownext"
        with pytest.raises(ValueError, match="unknownext"):
            client.download("/echo", Message(id=1, message="x"), dest=out)

    def test_empty_response_raises_and_preserves_dest(
        self, client: HTTPClient, tmp_path: Path
    ) -> None:
        """A successful but empty response is rejected rather than written as a
        zero-byte file, leaving any existing destination untouched."""
        out = tmp_path / "out.json"
        out.write_bytes(b'{"old": true}')
        with pytest.raises(ValueError, match="empty"):
            client.download("/emptyResponse", Message(id=1, message="x"), dest=out)
        assert out.read_bytes() == b'{"old": true}'

    def test_large_response_streams(self, client: HTTPClient, tmp_path: Path) -> None:
        big = "a" * (1024 * 1024)
        out = tmp_path / "big.json"
        client.download("/echo", Message(id=1, message=big), dest=out)
        parsed = Message.model_validate_json(out.read_bytes())
        assert parsed.message == big


def _send_within(client: HTTPClient, seconds: float) -> Message | None:
    """Sends a request on another thread and returns its response, or None when it
    takes longer than seconds. A request on a pool whose one connection leaked never
    completes."""
    res: list[Message] = []

    def send() -> None:
        res.append(client.send("/echo", Message(id=1, message="x"), Message))

    thread = threading.Thread(target=send, daemon=True)
    thread.start()
    thread.join(seconds)
    return res[0] if res else None


@pytest.mark.http
class TestStream:
    def test_yields_the_body(self, client: HTTPClient) -> None:
        """Should hand back the response body in chunks the caller joins."""
        with client.stream(
            "/echo", Message(id=1, message="hello"), accept="application/json"
        ) as body:
            parsed = Message.model_validate_json(b"".join(body))
        assert parsed.id == 2
        assert parsed.message == "hello"

    def test_large_body(self, client: HTTPClient) -> None:
        big = "a" * (1024 * 1024)
        with client.stream(
            "/echo", Message(id=1, message=big), accept="application/json"
        ) as body:
            assert Message.model_validate_json(b"".join(body)).message == big

    def test_server_error_raises_before_the_first_chunk(
        self, client: HTTPClient
    ) -> None:
        with (
            pytest.raises(Error),
            client.stream(
                "/middlewareCheck",
                Message(id=1, message="x"),
                accept="application/json",
            ),
        ):
            pass

    def test_encoder_failing_before_it_writes_raises(self, client: HTTPClient) -> None:
        """Should raise the error of an encoder that fails before it writes."""
        with (
            pytest.raises(Exception, match="truncating encoder failed partway"),
            client.stream(
                "/truncated",
                Message(id=0, message="ab"),
                accept="application/x-truncated",
            ),
        ):
            pass

    def test_body_cut_short_raises(self, client: HTTPClient) -> None:
        """Should raise when the server cuts the body short."""
        with (
            client.stream(
                "/truncated",
                Message(id=1 << 14, message="ab"),
                accept="application/x-truncated",
            ) as body,
            pytest.raises(ProtocolError, match="Response ended prematurely"),
        ):
            b"".join(body)

    @pytest.mark.parametrize("chunks", [0, 1, None])
    def test_leaving_releases_the_connection(
        self, endpoint: URL, chunks: int | None
    ) -> None:
        """Should release the connection when the caller leaves the context, however
        much of the body it read."""
        client = create_http_client(endpoint.child("unary"), maxsize=1, block=True)
        with client.stream(
            "/echo", Message(id=1, message="a" * (1 << 20)), accept="application/json"
        ) as body:
            for _ in itertools.islice(body, chunks):
                pass
        assert _send_within(client, 5) == Message(id=2, message="x")

    def test_middleware_failure_releases_the_connection(self, endpoint: URL) -> None:
        """Should release the connection when a middleware fails after the request."""
        client = create_http_client(endpoint.child("unary"), maxsize=1, block=True)
        failures = [RuntimeError("stop")]

        def mw(ctx: Context, next: Next) -> Context:
            out = next(ctx)
            if failures:
                raise failures.pop()
            return out

        client.use(mw)
        with (
            pytest.raises(RuntimeError, match="stop"),
            client.stream(
                "/echo", Message(id=1, message="x"), accept="application/json"
            ),
        ):
            pass
        assert _send_within(client, 5) == Message(id=2, message="x")


class TestContext:
    def test_protocol_and_target(self, endpoint: URL) -> None:
        """Should give middleware the protocol and the full request URL as target."""
        client = create_http_client(endpoint.child("unary"))
        contexts: list[Context] = []

        def mw(ctx: Context, _: Next) -> Context:
            contexts.append(ctx)
            raise RuntimeError("stop")

        client.use(mw)
        with pytest.raises(RuntimeError, match="stop"):
            client.send("/echo", Message(id=1, message="hello"), Message)
        assert contexts[0].protocol == "http"
        assert contexts[0].target == "http://localhost:8080/unary/echo/"
        assert contexts[0].role == "client"
