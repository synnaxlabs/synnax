#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import threading
import time
import zlib
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import override

import pytest
from urllib3 import Retry

import freighter
from freighter import REQUEST_SIZE_LIMIT, URL
from x.codec import JSONCodec

from .interface import Message, create_http_client

OK_BODY = '{"id":1,"message":"ok"}'
JSON = {"Content-Type": "application/json"}


class _Server:
    """Answers each POST with the next (status, headers, body) reply after it reads the
    whole body, and records the size of each body. It speaks HTTP/1.1, keeps each
    connection open, and sends each body gap seconds after its headers, as a reverse
    proxy can."""

    gap = 0.005

    def __init__(self, *replies: tuple[int, dict[str, str], str]) -> None:
        self.replies = list(replies)
        self.sizes: list[int] = []
        server = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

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


class TestSizeLimit:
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

    @pytest.mark.parametrize(
        ("content_type", "body"),
        [
            ("text/plain", "too large"),
            ("application/json", '{"type":"freighter.unreachable","data":"x"}'),
            ("application/json", '{"type":"sy.validation","data":"too big"}'),
            ("application/json", "{not json"),
        ],
        ids=["text", "unreachable_payload", "validation_payload", "bad_json"],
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
        s = make_server(
            (413, {"Retry-After": "0", "Content-Type": "text/plain"}, ""),
            (200, JSON, OK_BODY),
        )
        client = create_http_client(s.url, retries=Retry(total=3, other=0))
        with pytest.raises(freighter.RequestTooLarge):
            client.send("/echo", Message(id=1, message="a"), Message)
        assert len(s.sizes) == 1


@pytest.fixture
def endless_url() -> Iterator[URL]:
    """The URL of a server whose gzip response body never ends."""

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            self.rfile.read(int(self.headers["Content-Length"]))
            self.send_response(200)
            self.send_header("Content-Encoding", "gzip")
            self.end_headers()
            packer = zlib.compressobj(wbits=31)
            try:
                while True:
                    self.wfile.write(packer.compress(bytes(1 << 20)))
            except OSError:
                pass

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


class TestResponseSize:
    LIMIT = 1024

    @classmethod
    def sized(cls, size: int) -> str:
        """Returns a JSON message of size bytes."""
        empty = len(json.dumps({"id": 1, "message": ""}))
        return json.dumps({"id": 1, "message": "a" * (size - empty)})

    def test_send_reads_the_limit(self, make_server: type[_Server]) -> None:
        """Should read a body of exactly the limit."""
        s = make_server((200, JSON, self.sized(self.LIMIT)))
        client = create_http_client(s.url, response_size_limit=self.LIMIT)
        assert client.send("/echo", Message(id=1, message="a"), Message).id == 1

    @pytest.mark.parametrize("status", [200, 400, 500])
    def test_refuses_one_byte_more(
        self, make_server: type[_Server], tmp_path: Path, status: int
    ) -> None:
        """Should raise ReceiveOverflow, and send the next request on the client."""
        large = (status, JSON, self.sized(self.LIMIT + 1))
        s = make_server(large, large, (200, JSON, OK_BODY))
        client = create_http_client(s.url, response_size_limit=self.LIMIT)
        path = tmp_path / "file.json"
        path.write_bytes(b"{}")
        message = Message(id=1, message="a")
        with pytest.raises(freighter.ReceiveOverflow, match="more than 1024 bytes"):
            client.send("/echo", message, Message)
        with pytest.raises(freighter.ReceiveOverflow, match="more than 1024 bytes"):
            client.upload("/upload", path, Message)
        assert client.send("/echo", message, Message).id == 1

    def test_stops_a_body_that_does_not_end(self, endless_url: URL) -> None:
        """Should stop reading soon after the limit."""
        client = create_http_client(endless_url, response_size_limit=self.LIMIT)
        with pytest.raises(freighter.ReceiveOverflow):
            client.send("/echo", Message(id=1, message="a"), Message)

    def test_does_not_limit_a_download(
        self, make_server: type[_Server], tmp_path: Path
    ) -> None:
        """Should write a body larger than the limit to the file."""
        body = self.sized(self.LIMIT * 100)
        s = make_server((200, JSON, body))
        client = create_http_client(s.url, response_size_limit=self.LIMIT)
        dest = tmp_path / "out.json"
        client.download("/download", Message(id=1, message="a"), dest=dest)
        assert dest.read_text(encoding="utf-8") == body


class TestUploadStatus:
    @pytest.mark.parametrize(("status", "body"), [(400, ""), (400, "{"), (500, "")])
    def test_status_without_service_error(
        self, make_server: type[_Server], tmp_path: Path, status: int, body: str
    ) -> None:
        """Should keep the status of an upload that returns no service error."""
        s = make_server((status, JSON, body))
        path = tmp_path / "file.json"
        path.write_bytes(b"{}")
        with pytest.raises(freighter.HTTPStatusError) as exc:
            create_http_client(s.url).upload("/upload", path, Message)
        assert exc.value.status == status
        assert s.sizes == [path.stat().st_size]

    def test_too_large(self, make_server: type[_Server], tmp_path: Path) -> None:
        """Should raise RequestTooLarge with no sizes for an HTTP 413 on an upload."""
        s = make_server((413, JSON, ""))
        path = tmp_path / "file.json"
        path.write_bytes(b"{}")
        with pytest.raises(freighter.RequestTooLarge) as exc:
            create_http_client(s.url).upload("/upload", path, Message)
        assert exc.value.size is None
        assert exc.value.limit is None
        assert s.sizes == [path.stat().st_size]


class TestKeepAliveAfterAnError:
    @pytest.mark.parametrize(
        ("status", "error"),
        [(413, freighter.RequestTooLarge), (502, freighter.HTTPStatusError)],
        ids=["413", "502"],
    )
    @pytest.mark.parametrize("body", ["", "too large"], ids=["empty", "text"])
    def test_send_after_an_error_on_a_download(
        self,
        make_server: type[_Server],
        tmp_path: Path,
        status: int,
        error: type[Exception],
        body: str,
    ) -> None:
        """Should send the next request on the same client after a 413 or a 502 on a
        download from a target that keeps the connection open."""
        s = make_server(
            (status, {"Content-Type": "text/plain"}, body),
            (200, JSON, OK_BODY),
        )
        client = create_http_client(s.url)
        with pytest.raises(error):
            client.download(
                "/download", Message(id=1, message="a"), dest=tmp_path / "out.json"
            )
        assert client.send("/echo", Message(id=1, message="a"), Message).id == 1
        assert len(s.sizes) == 2

    @pytest.mark.parametrize("first", ["send", "upload"])
    def test_send_after_a_413_on_a_unary(
        self, make_server: type[_Server], tmp_path: Path, first: str
    ) -> None:
        """Should send the next request on the same client after a 413 with a body on
        a send or an upload from a target that keeps the connection open."""
        s = make_server(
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
