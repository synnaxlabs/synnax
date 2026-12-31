#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import override

from freighter import HTTPClient
from freighter.url import URL
from synnax import impact
from synnax.exceptions import create_registry
from x.codec import JSONCodec


class HTTPCore:
    """Answers each POST with the next status and body, as a Core over HTTP. A spec that
    needs no records uses it instead of a running Core.
    """

    def __init__(self) -> None:
        self.replies: list[tuple[int, str | bytes]] = []
        self.sent: list[tuple[str, bytes]] = []
        """The path of each request, with no query, and its body."""
        self.delay = 0.0
        """The seconds that each answer takes."""
        core = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                path = self.path.partition("?")[0].rstrip("/")
                core.sent.append((path, self._read_body()))
                status, body = core.replies.pop(0)
                data = body.encode() if isinstance(body, str) else body
                time.sleep(core.delay)
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def _read_body(self) -> bytes:
                if self.headers.get("Transfer-Encoding") != "chunked":
                    return self.rfile.read(int(self.headers.get("Content-Length", 0)))
                body = b""
                while (size := int(self.rfile.readline(), 16)) > 0:
                    body += self.rfile.read(size)
                    self.rfile.readline()
                self.rfile.readline()
                return body

            @override
            def log_message(self, *_: object) -> None:
                pass

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        # The server looks for a shutdown once per interval, 0.5 s by default.
        threading.Thread(
            target=self._server.serve_forever, args=(0.01,), daemon=True
        ).start()
        self.url = URL(host="127.0.0.1", port=self._server.server_address[1])
        self.http = HTTPClient(
            url=self.url,
            codec=JSONCodec(),
            registry=create_registry(impact.EXCEPTION_PROVIDER),
        )

    def close(self) -> None:
        self._server.shutdown()
        self._server.server_close()
