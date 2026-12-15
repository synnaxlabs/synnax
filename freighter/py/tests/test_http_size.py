#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import concurrent.futures as cf
import copy
import json
import pickle
import threading
import time
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import override

import pytest

import freighter
from freighter import REQUEST_SIZE_LIMIT, URL
from x.codec import JSONCodec
from x.exceptions import ExceptionPayload, Registry

from .interface import Message, create_http_client

OK_BODY = '{"id":1,"message":"ok"}'


class _Server:
    """Answers each POST with the next (status, headers, body) reply after it reads the
    whole body, and records the size of each body. It sends the body gap seconds
    after the headers."""

    gap = 0.0

    def __init__(self, *replies: tuple[int, dict[str, str], str]) -> None:
        self.replies = list(replies)
        self.sizes: list[int] = []
        server = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                size = 0
                if self.headers.get("Transfer-Encoding") == "chunked":
                    while True:
                        n = int(self.rfile.readline().strip(), 16)
                        self.rfile.read(n + 2)
                        size += n
                        if n == 0:
                            break
                else:
                    size = int(self.headers.get("Content-Length", 0))
                    self.rfile.read(size)
                server.sizes.append(size)
                status, headers, body = server.replies.pop(0)
                data = body.encode()
                self.send_response(status)
                for k, v in headers.items():
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                if server.gap > 0:
                    time.sleep(server.gap)
                self.wfile.write(data)

            @override
            def log_message(self, *_: object) -> None:
                pass

        self.http = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.http.serve_forever, daemon=True)
        self.thread.start()
        self.url = URL(host="127.0.0.1", port=self.http.server_address[1])

    def close(self) -> None:
        self.http.shutdown()
        self.http.server_close()


@pytest.fixture
def make_server() -> Iterator[type[_Server]]:
    made: list[_Server] = []

    class Made(_Server):
        def __init__(self, *replies: tuple[int, dict[str, str], str]) -> None:
            super().__init__(*replies)
            made.append(self)

    yield Made
    for s in made:
        s.close()


def _message_of_size(size: int, char: str = "x") -> Message:
    """Returns a Message whose JSON encoding has exactly size bytes, padded with
    char."""
    codec = JSONCodec()
    base = len(codec.encode(Message(id=1, message="")))
    width = len(char.encode())
    pad, rest = divmod(size - base, width)
    msg = Message(id=1, message=char * pad + "x" * rest)
    assert len(codec.encode(msg)) == size
    return msg


JSON = {"Content-Type": "application/json"}


class TestSizeLimit:
    def test_send_of_exactly_the_limit_is_sent(
        self, make_server: type[_Server]
    ) -> None:
        """Should send a body of exactly REQUEST_SIZE_LIMIT encoded bytes, once."""
        s = make_server((200, JSON, OK_BODY))
        client = create_http_client(s.url)
        client.send("/echo", _message_of_size(REQUEST_SIZE_LIMIT), Message)
        assert s.sizes == [REQUEST_SIZE_LIMIT]

    def test_send_one_byte_past_the_limit_is_refused(
        self, make_server: type[_Server]
    ) -> None:
        """Should refuse a body one byte past the limit with no request."""
        s = make_server()
        client = create_http_client(s.url)
        with pytest.raises(freighter.RequestTooLarge) as exc:
            client.send("/echo", _message_of_size(REQUEST_SIZE_LIMIT + 1), Message)
        assert exc.value.size == REQUEST_SIZE_LIMIT + 1
        assert exc.value.limit == REQUEST_SIZE_LIMIT
        assert s.sizes == []

    def test_send_of_multibyte_text_counts_bytes(
        self, make_server: type[_Server]
    ) -> None:
        """Should refuse a body of fewer characters than the limit whose UTF-8 bytes
        are past it."""
        s = make_server()
        client = create_http_client(s.url)
        msg = _message_of_size(REQUEST_SIZE_LIMIT + 1, char="é")
        assert msg.message is not None
        assert len(msg.message) < REQUEST_SIZE_LIMIT
        with pytest.raises(freighter.RequestTooLarge):
            client.send("/echo", msg, Message)
        assert s.sizes == []

    def test_upload_of_exactly_the_limit_is_sent(
        self, make_server: type[_Server], tmp_path: Path
    ) -> None:
        """Should send a file of exactly REQUEST_SIZE_LIMIT bytes, once."""
        s = make_server((200, JSON, OK_BODY))
        path = tmp_path / "file.json"
        path.write_bytes(b"{" + b" " * (REQUEST_SIZE_LIMIT - 2) + b"}")
        create_http_client(s.url).upload("/upload", path, Message)
        assert s.sizes == [REQUEST_SIZE_LIMIT]

    def test_upload_one_byte_past_the_limit_is_refused(
        self, make_server: type[_Server], tmp_path: Path
    ) -> None:
        """Should refuse a file one byte past the limit with no request."""
        s = make_server()
        path = tmp_path / "file.json"
        path.write_bytes(b"{" + b" " * (REQUEST_SIZE_LIMIT - 1) + b"}")
        with pytest.raises(freighter.RequestTooLarge) as exc:
            create_http_client(s.url).upload("/upload", path, Message)
        assert exc.value.size == REQUEST_SIZE_LIMIT + 1
        assert s.sizes == []

    def test_download_request_past_the_limit_is_refused(
        self, make_server: type[_Server], tmp_path: Path
    ) -> None:
        """Should refuse the request body of a download one byte past the limit."""
        s = make_server()
        with pytest.raises(freighter.RequestTooLarge):
            create_http_client(s.url).download(
                "/download",
                _message_of_size(REQUEST_SIZE_LIMIT + 1),
                dest=tmp_path / "out.json",
            )
        assert s.sizes == []


class TestContentTooLargeBodies:
    @pytest.mark.parametrize(
        ("content_type", "body"),
        [
            ("text/plain", ""),
            ("text/plain", "too large"),
            ("application/json", '{"type":"freighter.unreachable","data":"x"}'),
            ("application/json", '{"type":"sy.validation","data":"too big"}'),
            ("application/json", "{not json"),
        ],
        ids=["empty", "text", "unreachable_payload", "validation_payload", "bad_json"],
    )
    def test_413_bodies_give_request_too_large(
        self, make_server: type[_Server], content_type: str, body: str
    ) -> None:
        """Should raise RequestTooLarge, with no size or limit, for any 413 body, and
        send once."""
        s = make_server((413, {"Content-Type": content_type}, body))
        with pytest.raises(freighter.RequestTooLarge) as exc:
            create_http_client(s.url).send("/echo", Message(id=1, message="a"), Message)
        assert exc.value.size is None
        assert exc.value.limit is None
        assert len(s.sizes) == 1

    def test_413_with_retry_after_is_not_sent_again(
        self, make_server: type[_Server]
    ) -> None:
        """Should send once for a 413 with a Retry-After header, even with retries."""
        from urllib3 import Retry

        s = make_server(
            (413, {"Retry-After": "0", "Content-Type": "text/plain"}, ""),
            (200, JSON, OK_BODY),
        )
        client = create_http_client(s.url, retries=Retry(total=3, other=0))
        with pytest.raises(freighter.RequestTooLarge):
            client.send("/echo", Message(id=1, message="a"), Message)
        assert len(s.sizes) == 1

    def test_413_on_a_download_gives_request_too_large(
        self, make_server: type[_Server], tmp_path: Path
    ) -> None:
        """Should raise RequestTooLarge for a 413 on a download."""
        s = make_server((413, {"Content-Type": "text/plain"}, ""))
        with pytest.raises(freighter.RequestTooLarge):
            create_http_client(s.url).download(
                "/download", Message(id=1, message="a"), dest=tmp_path / "out.json"
            )

    def test_connection_is_reusable_after_a_413(
        self, make_server: type[_Server]
    ) -> None:
        """Should send the next request after a 413 on the same client."""
        s = make_server(
            (413, {"Content-Type": "text/plain"}, "x"), (200, JSON, OK_BODY)
        )
        client = create_http_client(s.url)
        with pytest.raises(freighter.RequestTooLarge):
            client.send("/echo", Message(id=1, message="a"), Message)
        assert client.send("/echo", Message(id=1, message="a"), Message).id == 1


def _registry() -> Registry:
    r = Registry()
    r.register(freighter.EXCEPTION_PROVIDER)
    return r


SIZED = freighter.RequestTooLarge("[freighter] the request has 5 bytes", 5, 4)
BARE = freighter.RequestTooLarge("[freighter] x refused the request as too large")


class TestRequestTooLargeRoundTrip:
    @pytest.mark.parametrize("exc", [SIZED, BARE], ids=["sized", "bare"])
    def test_pickle(self, exc: freighter.RequestTooLarge) -> None:
        """Should keep the type, message, size, and limit through pickle."""
        got = pickle.loads(pickle.dumps(exc))
        assert type(got) is freighter.RequestTooLarge
        assert str(got) == str(exc)
        assert got.size == exc.size
        assert got.limit == exc.limit

    @pytest.mark.parametrize("exc", [SIZED, BARE], ids=["sized", "bare"])
    @pytest.mark.parametrize("fn", [copy.copy, copy.deepcopy], ids=["copy", "deep"])
    def test_copy(self, exc: freighter.RequestTooLarge, fn: object) -> None:
        """Should keep the message, size, and limit through copy and deepcopy."""
        got = fn(exc)  # type: ignore[operator]
        assert type(got) is freighter.RequestTooLarge
        assert str(got) == str(exc)
        assert (got.size, got.limit) == (exc.size, exc.limit)

    @pytest.mark.parametrize("exc", [SIZED, BARE], ids=["sized", "bare"])
    def test_registry(self, exc: freighter.RequestTooLarge) -> None:
        """Should keep the message, size, and limit through encode and decode."""
        got = _registry().decode(_registry().encode(exc))
        assert isinstance(got, freighter.RequestTooLarge)
        assert str(got) == str(exc)
        assert (got.size, got.limit) == (exc.size, exc.limit)

    def test_decode_typescript_payload(self) -> None:
        """Should decode the payload that the TypeScript encoder writes."""
        data = json.dumps({"message": "m", "size": 4194305, "limit": 4194304})
        got = _registry().decode(
            ExceptionPayload(type="freighter.request_too_large", data=data)
        )
        assert isinstance(got, freighter.RequestTooLarge)
        assert (got.size, got.limit) == (4194305, 4194304)

    @pytest.mark.parametrize(
        "exc",
        [
            freighter.Unreachable(target="http://x", message="down"),
            freighter.NoTLS(target="http://x", message="no tls"),
        ],
        ids=["unreachable", "no_tls"],
    )
    def test_unreachable_pickle_and_copy(self, exc: freighter.Unreachable) -> None:
        """Should keep the type, target, and message through pickle and copy."""
        for got in (pickle.loads(pickle.dumps(exc)), copy.copy(exc)):
            assert type(got) is type(exc)
            assert got.target == exc.target
            assert str(got) == str(exc)


def _raise_too_large() -> None:
    raise freighter.RequestTooLarge("[freighter] too large", 5, 4)


def test_request_too_large_crosses_a_process_pool() -> None:
    """Should give the caller of a process pool the RequestTooLarge of its worker."""
    with cf.ProcessPoolExecutor(1) as pool:
        with pytest.raises(freighter.RequestTooLarge) as exc:
            pool.submit(_raise_too_large).result(timeout=30)
        assert (exc.value.size, exc.value.limit) == (5, 4)


class _KeepAliveServer(_Server):
    """A _Server that speaks HTTP/1.1, keeps each connection open, and sends each body
    5 ms after its headers, as a reverse proxy can."""

    gap = 0.005

    def __init__(self, *replies: tuple[int, dict[str, str], str]) -> None:
        super().__init__(*replies)
        self.http.RequestHandlerClass.protocol_version = "HTTP/1.1"


@pytest.fixture
def keep_alive() -> Iterator[type[_KeepAliveServer]]:
    made: list[_Server] = []

    class Made(_KeepAliveServer):
        def __init__(self, *replies: tuple[int, dict[str, str], str]) -> None:
            super().__init__(*replies)
            made.append(self)

    yield Made
    for s in made:
        s.close()


class TestKeepAliveAfterAnError:
    @pytest.mark.parametrize("body", ["", "too large"], ids=["empty", "text"])
    def test_send_after_a_413_on_a_download(
        self, keep_alive: type[_KeepAliveServer], tmp_path: Path, body: str
    ) -> None:
        """Should send the next request on the same client after a 413 on a download
        from a target that keeps the connection open."""
        s = keep_alive(
            (413, {"Content-Type": "text/plain"}, body),
            (200, JSON, OK_BODY),
        )
        client = create_http_client(s.url)
        with pytest.raises(freighter.RequestTooLarge):
            client.download(
                "/download", Message(id=1, message="a"), dest=tmp_path / "out.json"
            )
        try:
            got = client.send("/echo", Message(id=1, message="a"), Message)
        except freighter.Unreachable as e:
            pytest.fail(
                f"the target got {len(s.sizes)} requests and answered the second "
                f"with 200, but the client raised {e!r}"
            )
        assert got.id == 1

    @pytest.mark.parametrize("body", ["", "too large"], ids=["empty", "text"])
    def test_send_after_a_502_on_a_download(
        self, keep_alive: type[_KeepAliveServer], tmp_path: Path, body: str
    ) -> None:
        """Should send the next request on the same client after a 502 on a download
        from a target that keeps the connection open."""
        s = keep_alive(
            (502, {"Content-Type": "text/plain"}, body),
            (200, JSON, OK_BODY),
        )
        client = create_http_client(s.url)
        with pytest.raises(freighter.HTTPStatusError):
            client.download(
                "/download", Message(id=1, message="a"), dest=tmp_path / "out.json"
            )
        assert client.send("/echo", Message(id=1, message="a"), Message).id == 1
        assert len(s.sizes) == 2

    @pytest.mark.parametrize("first", ["send", "upload"])
    def test_send_after_a_413_on_a_unary(
        self, keep_alive: type[_KeepAliveServer], tmp_path: Path, first: str
    ) -> None:
        """Should send the next request on the same client after a 413 with a body on
        a send or an upload from a target that keeps the connection open."""
        s = keep_alive(
            (413, {"Content-Type": "text/plain"}, "too large"),
            (200, JSON, OK_BODY),
        )
        client = create_http_client(s.url)
        path = tmp_path / "file.json"
        path.write_text("{}", encoding="utf-8")
        with pytest.raises(freighter.RequestTooLarge):
            if first == "send":
                client.send("/echo", Message(id=1, message="a"), Message)
            else:
                client.upload("/upload", path, Message)
        assert client.send("/echo", Message(id=1, message="a"), Message).id == 1
