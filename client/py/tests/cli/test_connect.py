#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import socket
import threading
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import override

import pytest

from synnax.cli import connect
from synnax.config import Clusters, File, PartialOptions
from tests.cli.scripted import Scripted
from tests.memory_keyring import MemoryKeyring


@pytest.fixture
def clusters(tmp_path: Path) -> Clusters:
    return Clusters(File(config_dir=tmp_path), MemoryKeyring())


@pytest.fixture
def closed_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port: int = s.getsockname()[1]
    return port


@pytest.fixture
def silent_port() -> Iterator[int]:
    """A port that accepts a connection and never responds."""
    listener = socket.create_server(("127.0.0.1", 0))

    def hold() -> None:
        conn, _ = listener.accept()
        with conn:
            while conn.recv(1 << 16):
                pass

    thread = threading.Thread(target=hold, daemon=True)
    thread.start()
    with listener:
        yield int(listener.getsockname()[1])
        thread.join(10)


@pytest.fixture
def tls_port() -> Iterator[int]:
    """A port that answers plain HTTP as a Core with TLS does: with a redirect to
    HTTPS."""

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            self.rfile.read(int(self.headers["Content-Length"]))
            self.send_response(301)
            port = server.server_address[1]
            self.send_header("Location", f"https://127.0.0.1:{port}{self.path}")
            self.send_header("Content-Length", "0")
            self.end_headers()

        @override
        def log_message(self, format: str, *args: object) -> None:
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True)
    thread.start()
    yield int(server.server_address[1])
    server.shutdown()
    server.server_close()
    thread.join(10)


@pytest.fixture
def busy_port() -> Iterator[int]:
    """A port where each request gets the error of a Core too busy to check a
    password."""

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            self.rfile.read(int(self.headers.get("Content-Length", 0)))
            body = json.dumps({"type": "sy.auth.busy", "data": "busy"}).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        @override
        def log_message(self, format: str, *args: object) -> None:
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    yield int(server.server_address[1])
    server.shutdown()
    server.server_close()
    thread.join(10)


@pytest.mark.cli
class TestPromptedConnection:
    def test_connects_to_prompted_address(
        self, clusters: Clusters, closed_port: int
    ) -> None:
        """Should connect to the host and port from the answers."""
        user = Scripted("127.0.0.1", closed_port, "admin", "secret", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert not any("CA certificate" in q for q in user.questions)
        line = user.err.getvalue().splitlines()[-1]
        assert line.startswith(f"Cannot reach Core at 127.0.0.1:{closed_port}: ")
        assert line.count("Cannot reach Core") == 1
        assert clusters.get() is None

    def test_no_response(self, clusters: Clusters, silent_port: int) -> None:
        """Should say that the server sent no response when it does not respond in
        time."""
        user = Scripted("127.0.0.1", silent_port, "admin", "secret", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert user.err.getvalue().splitlines()[-1] == (
            f"No response from Core at 127.0.0.1:{silent_port}"
        )
        assert clusters.get() is None

    def test_busy_core(self, clusters: Clusters, busy_port: int) -> None:
        """Should say that the Core is busy, not that the credentials are wrong, when
        the Core checks no password."""
        user = Scripted("127.0.0.1", busy_port, "admin", "secret", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert user.err.getvalue().splitlines()[-1] == (
            f"The Core at 127.0.0.1:{busy_port} is too busy to check the credentials. "
            "Try again later."
        )
        assert clusters.get() is None

    def test_core_with_tls(self, clusters: Clusters, tls_port: int) -> None:
        """Should say to use TLS, and how to trust the Core, when the Core uses TLS."""
        user = Scripted("127.0.0.1", tls_port, "admin", "secret", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert user.err.getvalue().splitlines()[-1] == (
            f"The Core at 127.0.0.1:{tls_port} uses TLS. Run `sy login` again with "
            "TLS. If this computer does not trust the certificate of the Core, give "
            "its CA certificate with --ca-cert."
        )

    def test_defaults(self, clusters: Clusters) -> None:
        """Should use the default host, port, and username for empty answers."""
        user = Scripted("", "", "", "secret", "", "")
        assert not connect.log_in(user.prompt, clusters)
        assert user.questions == [
            "Host [localhost]: ",
            "Port [9090]: ",
            "Username [synnax]: ",
            "Password: ",
            "Connect without TLS? [y/N]: ",
            "CA certificate path (empty for system roots): ",
        ]

    def test_asks_only_for_what_is_not_given(
        self, clusters: Clusters, closed_port: int
    ) -> None:
        """Should not ask for the options that the flags give."""
        user = Scripted("admin", "secret")
        given = PartialOptions(host="127.0.0.1", port=closed_port, insecure=True)
        assert not connect.log_in(user.prompt, clusters, given)
        assert user.questions == ["Username [synnax]: ", "Password: "]
        assert f"127.0.0.1:{closed_port}" in user.err.getvalue()

    def test_given_ca_cert_means_tls(self, clusters: Clusters, tmp_path: Path) -> None:
        """Should ask no TLS question when a CA certificate is given."""
        user = Scripted("admin", "secret")
        ca_cert = str(tmp_path / "missing.crt")
        given = PartialOptions(host="127.0.0.1", port=1, ca_cert=ca_cert)
        assert not connect.log_in(user.prompt, clusters, given)
        assert user.questions == ["Username [synnax]: ", "Password: "]
        assert "Cannot load the CA certificate" in user.err.getvalue()

    def test_api_key_asks_nothing(self, clusters: Clusters, closed_port: int) -> None:
        """Should ask nothing with an API key, and use TLS when no flag turns it off."""
        user = Scripted()
        given = PartialOptions(host="127.0.0.1", port=closed_port, api_key="syk_k")
        assert not connect.log_in(user.prompt, clusters, given)
        assert user.questions == []
        assert f"127.0.0.1:{closed_port}" in user.err.getvalue()
        assert clusters.get() is None

    def test_asks_again_for_a_port_that_is_not_an_integer(
        self, clusters: Clusters, closed_port: int
    ) -> None:
        """Should ask for the port again until the answer is an integer."""
        user = Scripted("127.0.0.1", "abc", closed_port, "admin", "secret", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert user.questions.count("Port [9090]: ") == 2
        assert "'abc' is not an integer." in user.err.getvalue()

    @pytest.mark.parametrize("answer", ["0", "-1", "65536", "70000"])
    def test_asks_again_for_a_port_out_of_range(
        self, clusters: Clusters, closed_port: int, answer: str
    ) -> None:
        """Should ask for the port again until the answer is from 1 to 65535."""
        user = Scripted("127.0.0.1", answer, closed_port, "admin", "secret", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert user.questions.count("Port [9090]: ") == 2
        assert f"{answer} is not a port from 1 to 65535." in user.err.getvalue()
        assert f"127.0.0.1:{closed_port}" in user.err.getvalue()

    def test_asks_again_for_an_unknown_yes_or_no(
        self, clusters: Clusters, closed_port: int
    ) -> None:
        """Should ask the TLS question again until the answer is yes or no."""
        user = Scripted("127.0.0.1", closed_port, "admin", "secret", "maybe", "y")
        assert not connect.log_in(user.prompt, clusters)
        assert user.questions.count("Connect without TLS? [y/N]: ") == 2

    @pytest.mark.parametrize("contents", [None, "not a certificate"])
    def test_bad_ca_cert(
        self,
        clusters: Clusters,
        tmp_path: Path,
        closed_port: int,
        monkeypatch: pytest.MonkeyPatch,
        contents: str | None,
    ) -> None:
        """Should report a missing or invalid CA certificate by its absolute path
        instead of raising."""
        ca_cert = tmp_path / "ca.crt"
        if contents is not None:
            ca_cert.write_text(contents)
        monkeypatch.chdir(tmp_path)
        user = Scripted("127.0.0.1", closed_port, "admin", "secret", "n", "ca.crt")
        assert not connect.log_in(user.prompt, clusters)
        assert user.questions[-1] == "CA certificate path (empty for system roots): "
        assert str(ca_cert.resolve()) in user.err.getvalue().splitlines()[-1]
