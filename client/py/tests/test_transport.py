#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import os
import socket
import ssl
import subprocess
import sys
import threading
import warnings
from collections.abc import Callable, Iterator
from datetime import UTC, datetime, timedelta
from http.server import BaseHTTPRequestHandler, HTTPServer
from ipaddress import ip_address
from pathlib import Path
from typing import override

import pytest
import trustme
from cryptography import x509
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.hashes import SHA256
from cryptography.hazmat.primitives.serialization import (
    Encoding,
    NoEncryption,
    PrivateFormat,
)
from cryptography.x509.oid import NameOID
from urllib3 import HTTPConnectionPool, Timeout as HTTPTimeout
from urllib3.connection import HTTPConnection
from urllib3.exceptions import MaxRetryError, NewConnectionError, ProxyError
from websockets.asyncio import server as async_server
from websockets.sync.server import ServerConnection, serve

import synnax as sy
from alamos import NOOP
from freighter import (
    URL,
    Context,
    Empty,
    HTTPClient,
    Interrupted,
    Next,
    Timeout,
    Unreachable,
)
from freighter.mock import MockUnaryClient
from freighter.websocket import Message
from synnax import connection, transport
from synnax.exceptions import InProgressError, create_registry
from synnax.telem import CrudeTimeSpan, TimeSpan, Timestamp
from synnax.transport import PostQuantumTLSWarning, Transport
from x.codec import JSONCodec


@pytest.fixture
def stream_endpoint() -> Iterator[tuple[URL, list[str]]]:
    """Serves a stream that acks the open, then holds the connection. Records the path
    of each request."""
    codec = JSONCodec()
    paths: list[str] = []

    def handler(ws: ServerConnection) -> None:
        assert ws.request is not None
        paths.append(ws.request.path)
        ws.send(codec.encode(Message[Empty](type="open", payload=Empty())))
        ws.recv()

    with serve(handler, "localhost", 0) as server:
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        yield URL(host="localhost", port=server.socket.getsockname()[1]), paths
        server.shutdown()
        thread.join()


# A server on localhost listens on a port per address family, so a client can reach
# another server on the same port number.
_HOST = "127.0.0.1"


class _EchoHandler(BaseHTTPRequestHandler):
    def do_POST(self) -> None:
        body = self.rfile.read(int(self.headers["Content-Length"]))
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class _EchoServer(HTTPServer):
    @override
    def handle_error(self, request: object, client_address: object) -> None:
        # pytest reports an error that reaches threading.excepthook with its full
        # traceback. The default handler prints to stderr, which pytest can stop
        # capturing in the middle of the traceback.
        exc = sys.exception()
        assert exc is not None
        threading.excepthook(
            threading.ExceptHookArgs(
                (type(exc), exc, exc.__traceback__, threading.current_thread())
            )
        )


async def _open_ack(ws: async_server.ServerConnection) -> None:
    await ws.send(JSONCodec().encode(Message[Empty](type="open", payload=Empty())))
    await ws.recv()


@pytest.fixture(scope="module")
def certs(tmp_path_factory: pytest.TempPathFactory) -> tuple[Path, Path]:
    """Writes a CA certificate, and a server certificate chain and key that the CA
    signs. Returns the two paths."""
    ca = trustme.CA()
    directory = tmp_path_factory.mktemp("certs")
    ca_path, server_path = directory / "ca.crt", directory / "server.pem"
    ca.cert_pem.write_to_path(str(ca_path))
    ca.issue_cert(_HOST).private_key_and_cert_chain_pem.write_to_path(str(server_path))
    return ca_path, server_path


@pytest.fixture
def ca_cert(certs: tuple[Path, Path]) -> str:
    return str(certs[0])


@pytest.fixture
def server_ctx(certs: tuple[Path, Path]) -> ssl.SSLContext:
    ctx = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
    ctx.load_cert_chain(certs[1])
    return ctx


def _sign(
    subject: str,
    key: ec.EllipticCurvePrivateKey,
    issuer_key: ec.EllipticCurvePrivateKey,
    *,
    ca: bool,
) -> bytes:
    """Signs a certificate for the key as the CA of a Core does, and returns its PEM
    text."""

    def name(text: str) -> x509.Name:
        return x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, text)])

    now = datetime.now(UTC)
    builder = (
        x509.CertificateBuilder()
        .subject_name(name(subject))
        .issuer_name(name("Synnax CA"))
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - timedelta(days=1))
        .not_valid_after(now + timedelta(days=1))
        .add_extension(
            x509.BasicConstraints(ca=ca, path_length=1 if ca else None), critical=True
        )
        .add_extension(
            x509.KeyUsage(
                digital_signature=True,
                content_commitment=ca,
                key_encipherment=False,
                data_encipherment=False,
                key_agreement=True,
                key_cert_sign=ca,
                crl_sign=False,
                encipher_only=False,
                decipher_only=False,
            ),
            critical=True,
        )
        .add_extension(
            x509.SubjectKeyIdentifier.from_public_key(key.public_key()), critical=False
        )
        .add_extension(
            x509.AuthorityKeyIdentifier.from_issuer_public_key(issuer_key.public_key()),
            critical=False,
        )
    )
    if not ca:
        hosts = x509.SubjectAlternativeName([x509.IPAddress(ip_address(_HOST))])
        builder = builder.add_extension(hosts, critical=False)
    return builder.sign(issuer_key, SHA256()).public_bytes(Encoding.PEM)


@pytest.fixture(scope="module")
def replaced_ca(tmp_path_factory: pytest.TempPathFactory) -> dict[str, Path]:
    """Writes the files of a Core whose CA a new one replaces. Both CAs have the same
    name. The chain is the certificate of the Core, the key of the new CA signed by the
    old one, the old CA, and the new CA."""
    old_key, new_key, key = (ec.generate_private_key(ec.SECP256R1()) for _ in range(3))
    old = _sign("Synnax CA", old_key, old_key, ca=True)
    new = _sign("Synnax CA", new_key, new_key, ca=True)
    cross = _sign("Synnax CA", new_key, old_key, ca=True)
    key_pem = key.private_bytes(Encoding.PEM, PrivateFormat.PKCS8, NoEncryption())
    leaf = _sign("Synnax Node", key, new_key, ca=False)
    old_leaf = _sign("Synnax Node", key, old_key, ca=False)
    directory = tmp_path_factory.mktemp("replaced")
    paths: dict[str, Path] = {}
    for name, blocks in {
        "old": [old],
        "new": [new],
        "both": [old, new],
        "chain": [key_pem, leaf, cross, old, new],
        "old_chain": [key_pem, old_leaf, old],
        "new_chain": [key_pem, leaf, new],
    }.items():
        paths[name] = directory / f"{name}.pem"
        paths[name].write_bytes(b"".join(blocks))
    return paths


@pytest.fixture
def tls_endpoints(server_ctx: ssl.SSLContext) -> Iterator[tuple[URL, URL]]:
    """Serves HTTP and WebSocket endpoints with a certificate that the certs fixture
    signs. Yields the HTTP URL, then the WebSocket URL."""
    http = _EchoServer((_HOST, 0), _EchoHandler)
    http.socket = server_ctx.wrap_socket(http.socket, server_side=True)
    threading.Thread(target=http.serve_forever, args=(0.01,), daemon=True).start()
    # The sync websockets server drops some TLS 1.3 handshakes.
    loop = asyncio.new_event_loop()
    threading.Thread(target=loop.run_forever, daemon=True).start()

    async def start() -> async_server.Server:
        return await async_server.serve(_open_ack, _HOST, 0, ssl=server_ctx)

    ws = asyncio.run_coroutine_threadsafe(start(), loop).result()
    yield (
        URL(host=_HOST, port=http.server_address[1]),
        URL(host=_HOST, port=next(iter(ws.sockets)).getsockname()[1]),
    )

    async def stop() -> None:
        ws.close()
        await ws.wait_closed()

    asyncio.run_coroutine_threadsafe(stop(), loop).result()
    loop.call_soon_threadsafe(loop.stop)
    http.shutdown()
    http.server_close()


def _transport(
    url: URL,
    ca_cert: str | None = None,
    python_version: tuple[int, ...] = sys.version_info[:3],
) -> Transport:
    return Transport(
        url=url,
        instrumentation=NOOP,
        registry=create_registry(),
        secure=True,
        ca_cert=ca_cert,
        python_version=python_version,
    )


# The key exchange groups that a Core in cnsa2 mode accepts.
_CNSA2_GROUPS = "SecP384r1MLKEM1024:MLKEM1024"


def _limit_groups(server_ctx: ssl.SSLContext, groups: str) -> None:
    """Limits the key exchange groups of the server, or skips the spec when this Python
    cannot."""
    if ssl.OPENSSL_VERSION_INFO[:2] < (3, 5):
        pytest.skip("ML-KEM groups need OpenSSL 3.5")
    if sys.version_info >= (3, 15):
        server_ctx.set_groups(groups)
    else:
        pytest.skip("A server can limit its key exchange groups from Python 3.15")


async def _connect(endpoints: tuple[URL, URL], ca_cert: str | None = None) -> None:
    http_url, ws_url = endpoints
    _transport(http_url, ca_cert).unary.send("/", Empty(), Empty)
    _transport(ws_url, ca_cert).stream.stream("/", Empty, Empty).close_send()
    stream = await _transport(ws_url, ca_cert).stream_async.stream("/", Empty, Empty)
    await stream.close_send()


class TestTransport:
    @pytest.mark.parametrize(
        ("given", "connect", "stream"),
        [(None, 5, 10), (2, 2, 2), (TimeSpan.SECOND, 1, 1)],
    )
    def test_open_timeout(
        self, given: CrudeTimeSpan | None, connect: float, stream: float
    ) -> None:
        """Should limit a connection and a stream by their own defaults, and both by a
        given value."""
        t = Transport(
            url=URL(host=_HOST, port=1),
            instrumentation=NOOP,
            registry=create_registry(),
            open_timeout=given,
        )
        assert t.stream._open_timeout == stream
        assert t.stream_async._open_timeout == stream
        assert isinstance(t.file_transport, HTTPClient)
        for http in (t.file_transport, t.no_read_timeout):
            assert isinstance(http._timeout, HTTPTimeout)
            assert http._timeout.connect_timeout == connect

    def test_ca_cert_insecure(self) -> None:
        """Should reject a CA certificate for an insecure connection."""
        with pytest.raises(ValueError, match="secure"):
            Transport(
                url=URL(host="localhost", port=9090),
                instrumentation=NOOP,
                registry=create_registry(),
                ca_cert="/certs/ca.crt",
            )


class TestKeepAlive:
    @pytest.mark.parametrize(
        "keep_alive",
        [2, TimeSpan.SECOND * 2, timedelta(seconds=2)],
        ids=["seconds", "time_span", "timedelta"],
    )
    def test_sync(
        self, stream_endpoint: tuple[URL, list[str]], keep_alive: CrudeTimeSpan
    ) -> None:
        """Should ask the Core for keep-alives at the interval on a sync stream."""
        url, paths = stream_endpoint
        transport = Transport(
            url=url,
            instrumentation=NOOP,
            registry=create_registry(),
            keep_alive=keep_alive,
        )
        stream = transport.stream.stream("/", Empty, Empty)
        assert paths[0].endswith("?freighterctxkeep_alive=2000000000")
        stream.close_send()

    @pytest.mark.asyncio
    async def test_async(self, stream_endpoint: tuple[URL, list[str]]) -> None:
        """Should ask the Core for keep-alives at the interval on an async stream."""
        url, paths = stream_endpoint
        transport = Transport(
            url=url,
            instrumentation=NOOP,
            registry=create_registry(),
            keep_alive=TimeSpan.SECOND * 2,
        )
        stream = await transport.stream_async.stream("/", Empty, Empty)
        assert paths[0].endswith("?freighterctxkeep_alive=2000000000")
        await stream.close_send()

    def test_disabled(self, stream_endpoint: tuple[URL, list[str]]) -> None:
        """Should ask the Core for no keep-alives at a zero interval."""
        url, paths = stream_endpoint
        transport = Transport(
            url=url, instrumentation=NOOP, registry=create_registry(), keep_alive=0
        )
        stream = transport.stream.stream("/", Empty, Empty)
        assert "keep_alive" not in paths[0]
        stream.close_send()

    def test_sub_second_interval(self) -> None:
        """Should reject a nonzero interval under the Core's one second minimum."""
        with pytest.raises(ValueError, match="at least"):
            Transport(
                url=URL(host="localhost", port=9090),
                instrumentation=NOOP,
                registry=create_registry(),
                keep_alive=0.5,
            )

    def test_timeout_not_longer(self) -> None:
        """Should reject a timeout that is not longer than the interval."""
        with pytest.raises(ValueError, match="longer than the interval"):
            Transport(
                url=URL(host="localhost", port=9090),
                instrumentation=NOOP,
                registry=create_registry(),
                keep_alive=2,
                keep_alive_timeout=1,
            )


@pytest.mark.asyncio
class TestTLS:
    async def test_ca_cert(self, tls_endpoints: tuple[URL, URL], ca_cert: str) -> None:
        """Should trust a Core certificate that ca_cert signs."""
        await _connect(tls_endpoints, ca_cert)

    @pytest.mark.parametrize(
        ("trusted", "chain"),
        [
            ("both", "old_chain"),
            ("both", "new_chain"),
            ("old", "chain"),
            ("new", "chain"),
        ],
    )
    async def test_replaced_ca(
        self,
        server_ctx: ssl.SSLContext,
        tls_endpoints: tuple[URL, URL],
        replaced_ca: dict[str, Path],
        trusted: str,
        chain: str,
    ) -> None:
        """Should trust a file with two CAs, and a new CA that a trusted one signed."""
        server_ctx.load_cert_chain(replaced_ca[chain])
        await _connect(tls_endpoints, str(replaced_ca[trusted]))

    async def test_replaced_ca_not_signed(
        self,
        server_ctx: ssl.SSLContext,
        tls_endpoints: tuple[URL, URL],
        replaced_ca: dict[str, Path],
    ) -> None:
        """Should refuse a new CA that the trusted one did not sign."""
        server_ctx.load_cert_chain(replaced_ca["new_chain"])
        with pytest.raises(Unreachable):
            _transport(tls_endpoints[0], str(replaced_ca["old"])).unary.send(
                "/", Empty(), Empty
            )

    async def test_no_resend_after_send(
        self, server_ctx: ssl.SSLContext, ca_cert: str
    ) -> None:
        """Should not send a request again when the connection fails after the Core
        received it, unless replayable allows its target."""
        listener = socket.create_server((_HOST, 0))
        received: list[bytes] = []

        def serve() -> None:
            while True:
                try:
                    conn, _ = listener.accept()
                except OSError:
                    return
                with server_ctx.wrap_socket(conn, server_side=True) as tls:
                    received.append(tls.recv(65536))
                    # Bytes outside a TLS record fail the client's read with an
                    # SSL error.
                    with socket.socket(fileno=os.dup(tls.fileno())) as raw:
                        raw.sendall(b"\x00" * 64)

        threading.Thread(target=serve, daemon=True).start()
        client = Transport(
            url=URL(host=_HOST, port=listener.getsockname()[1]),
            instrumentation=NOOP,
            registry=create_registry(),
            secure=True,
            ca_cert=ca_cert,
            max_retries=2,
            sleep=lambda _: None,
        )
        try:
            with pytest.raises(Unreachable):
                client.unary.send("/label/create", Empty(), Empty)
        finally:
            listener.close()
        assert len(received) == 1

    async def test_x25519mlkem768(
        self,
        tls_endpoints: tuple[URL, URL],
        server_ctx: ssl.SSLContext,
        ca_cert: str,
    ) -> None:
        """Should negotiate X25519MLKEM768 with a Core that offers only that group."""
        _limit_groups(server_ctx, "X25519MLKEM768")
        await _connect(tls_endpoints, ca_cert)

    async def test_cnsa2(
        self,
        tls_endpoints: tuple[URL, URL],
        server_ctx: ssl.SSLContext,
        ca_cert: str,
    ) -> None:
        """Should connect to a Core that accepts only the CNSA 2.0 groups."""
        _limit_groups(server_ctx, _CNSA2_GROUPS)
        await _connect(tls_endpoints, ca_cert)

    async def test_cnsa2_system_store(
        self, tls_endpoints: tuple[URL, URL], server_ctx: ssl.SSLContext
    ) -> None:
        """Should offer the CNSA 2.0 groups through the system store, so the handshake
        reaches the certificate check."""
        _limit_groups(server_ctx, _CNSA2_GROUPS)
        with pytest.raises(ssl.SSLCertVerificationError):
            _transport(tls_endpoints[1]).stream.stream("/", Empty, Empty)

    async def test_cnsa2_gap(
        self,
        tls_endpoints: tuple[URL, URL],
        server_ctx: ssl.SSLContext,
        ca_cert: str,
    ) -> None:
        """Should name the missing CNSA 2.0 groups when a Python that cannot offer them
        connects to a Core that accepts only them."""
        _limit_groups(server_ctx, _CNSA2_GROUPS)
        # The asyncio server closes a refused handshake without the alert that the Core
        # sends, so the streams also dial the HTTP server.
        client = _transport(tls_endpoints[0], ca_cert, (3, 14, 6))
        cause = "Python 3.14.6 cannot choose TLS key exchange groups"
        with pytest.raises(Unreachable, match=cause):
            client.unary.send("/", Empty(), Empty)
        with pytest.raises(Unreachable, match=cause):
            client.stream.stream("/", Empty, Empty)
        with pytest.raises(Unreachable, match=cause):
            await client.stream_async.stream("/", Empty, Empty)

    async def test_cnsa2_gap_other_failure(
        self, tls_endpoints: tuple[URL, URL]
    ) -> None:
        """Should keep the error of a failure that is not a refused handshake when the
        Python cannot offer the CNSA 2.0 groups."""
        with pytest.raises(ssl.SSLCertVerificationError):
            _transport(tls_endpoints[1], python_version=(3, 14, 6)).stream.stream(
                "/", Empty, Empty
            )

    async def test_untrusted(self, tls_endpoints: tuple[URL, URL]) -> None:
        """Should reject a Core certificate that the system store does not trust."""
        http_url, ws_url = tls_endpoints
        with pytest.raises(Unreachable):
            _transport(http_url).unary.send("/", Empty(), Empty)
        with pytest.raises(ssl.SSLCertVerificationError):
            _transport(ws_url).stream.stream("/", Empty, Empty)
        with pytest.raises(ssl.SSLCertVerificationError):
            await _transport(ws_url).stream_async.stream("/", Empty, Empty)

    @pytest.mark.skipif(
        sys.platform != "linux", reason="The system store is OpenSSL only on Linux"
    )
    async def test_system_store(
        self,
        tls_endpoints: tuple[URL, URL],
        ca_cert: str,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should trust a Core certificate that the system store trusts."""
        monkeypatch.setenv("SSL_CERT_FILE", ca_cert)
        await _connect(tls_endpoints)

    @pytest.mark.skipif(
        sys.platform == "linux", reason="The system store is OpenSSL on Linux"
    )
    async def test_openssl_file(
        self,
        tls_endpoints: tuple[URL, URL],
        ca_cert: str,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should ignore the certificate file of Python's OpenSSL outside Linux."""
        monkeypatch.setenv("SSL_CERT_FILE", ca_cert)
        with pytest.raises(Unreachable):
            _transport(tls_endpoints[0]).unary.send("/", Empty(), Empty)


def _post_quantum_warnings(
    *, secure: bool, openssl_version: tuple[int, ...]
) -> list[warnings.WarningMessage]:
    """Builds two transports and returns the post-quantum warnings that they raise.
    The warning filters change before each build, which clears the record of the
    default filter."""
    with warnings.catch_warnings(record=True) as caught:
        for _ in range(2):
            warnings.simplefilter("always")
            Transport(
                url=URL(host="localhost", port=9090),
                instrumentation=NOOP,
                registry=create_registry(),
                secure=secure,
                openssl_version=openssl_version,
            )
    return [w for w in caught if issubclass(w.category, PostQuantumTLSWarning)]


@pytest.mark.skipif(
    sys.version_info < (3, 15) or ssl.OPENSSL_VERSION_INFO[:2] < (3, 5),
    reason="The client chooses groups from Python 3.15 and OpenSSL 3.5",
)
class TestConfiguredGroups:
    @pytest.mark.parametrize(
        ("groups", "configured"),
        [(None, False), ("X25519:P-256", True)],
        ids=["no_groups", "groups"],
    )
    def test_cnsa2_configured_groups(
        self, tmp_path: Path, groups: str | None, configured: bool
    ) -> None:
        """Should keep the groups that an OpenSSL configuration sets."""
        conf = tmp_path / "openssl.cnf"
        lines = ["openssl_conf = init", "[init]", "ssl_conf = ssl", "[ssl]"]
        if groups is not None:
            lines += ["system_default = tls", "[tls]", f"Groups = {groups}"]
        conf.write_text("\n".join(lines) + "\n", encoding="utf-8")
        script = "from synnax import transport; print(transport._groups_configured())"
        out = subprocess.run(
            [sys.executable, "-c", script],
            env={**os.environ, "OPENSSL_CONF": str(conf)},
            capture_output=True,
            check=True,
            text=True,
        )
        assert out.stdout.strip() == str(configured)


class TestPostQuantumWarning:
    @pytest.fixture(autouse=True)
    def _clear_warned(self) -> Iterator[None]:
        """Lets each spec warn as the first build in the process."""
        transport._warn_post_quantum.cache_clear()
        yield
        transport._warn_post_quantum.cache_clear()

    @pytest.mark.parametrize(
        ("version", "found"),
        [((3, 0, 0, 13, 0), "3.0.13"), ((1, 1, 1, 23, 15), "1.1.1")],
    )
    def test_old_openssl(self, version: tuple[int, ...], found: str) -> None:
        """Should warn once per process when TLS is on and OpenSSL is before 3.5, also
        after the warning filters change."""
        caught = _post_quantum_warnings(secure=True, openssl_version=version)
        assert len(caught) == 1
        assert f"OpenSSL {found}," in str(caught[0].message)

    @pytest.mark.parametrize("version", [(3, 5, 0, 0, 0), (4, 0, 0, 0, 0)])
    def test_new_openssl(self, version: tuple[int, ...]) -> None:
        """Should not warn when OpenSSL is 3.5 or later."""
        assert _post_quantum_warnings(secure=True, openssl_version=version) == []

    def test_insecure(self) -> None:
        """Should not warn when TLS is off."""
        caught = _post_quantum_warnings(secure=False, openssl_version=(3, 0, 0, 13, 0))
        assert caught == []

    def test_cnsa2_old_openssl(self) -> None:
        """Should name an OpenSSL before 3.5 as the reason that the client cannot offer
        the CNSA 2.0 groups."""
        old = (3, 0, 0, 13, 0)
        gap = transport._cnsa2_gap((3, 15, 0), old, lambda: False)
        assert gap is not None
        assert gap.startswith("this Python links OpenSSL 3.0.13")
        assert transport._cnsa2_gap((3, 13, 5), old, lambda: False) == gap
        assert transport._cnsa2_gap((3, 15, 0), (3, 5, 0, 0, 0), lambda: False) is None

    def test_cnsa2_configured_gap(self) -> None:
        """Should name an OpenSSL configuration that sets the groups as the reason."""
        gap = transport._cnsa2_gap((3, 15, 0), (3, 5, 0, 0, 0), lambda: True)
        assert gap is not None
        assert gap.startswith("an OpenSSL configuration sets the TLS key exchange")

    def test_exported(self) -> None:
        """Should export the warning class so that users can filter it."""
        assert sy.PostQuantumTLSWarning is PostQuantumTLSWarning


class _UnreachableHandler(BaseHTTPRequestHandler):
    def do_POST(self) -> None:
        self.rfile.read(int(self.headers["Content-Length"]))
        body = b'{"type": "freighter.unreachable", "data": "peer down"}'
        self.send_response(400)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class TestUnreachable:
    def test_closed_port(self) -> None:
        """Should name the Core when nothing listens at its address."""
        with socket.socket() as s:
            s.bind((_HOST, 0))
            port = s.getsockname()[1]
        transport = Transport(
            url=URL(host=_HOST, port=port),
            instrumentation=NOOP,
            registry=create_registry(),
            max_retries=0,
        )
        with pytest.raises(Unreachable) as exc:
            transport.unary.send("/", Empty(), Empty)
        assert str(exc.value).startswith(f"Cannot reach Core at {_HOST}:{port}: ")
        assert "Failed to establish a new connection" in str(exc.value)

    def test_sent_by_core(self) -> None:
        """Should name the Core ahead of the message of an Unreachable that the Core
        sends, which has no target."""
        server = HTTPServer((_HOST, 0), _UnreachableHandler)
        threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True).start()
        port = server.server_address[1]
        transport = Transport(
            url=URL(host=_HOST, port=port),
            instrumentation=NOOP,
            registry=create_registry(),
        )
        try:
            with pytest.raises(Unreachable) as exc:
                transport.unary.send("/", Empty(), Empty)
            assert str(exc.value) == f"Cannot reach Core at {_HOST}:{port}: peer down"
        finally:
            server.shutdown()
            server.server_close()


class _EmptyHandler(BaseHTTPRequestHandler):
    def body(self) -> bytes:
        return b"{}"

    def do_POST(self) -> None:
        self.rfile.read(int(self.headers["Content-Length"]))
        body = self.body()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def _serve(port: int, handler: type[BaseHTTPRequestHandler]) -> HTTPServer:
    server = HTTPServer((_HOST, port), handler)
    threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True).start()
    return server


class TestConnectRetry:
    """The retry of a request whose connection did not open."""

    @staticmethod
    def _closed_port() -> int:
        with socket.socket() as s:
            s.bind((_HOST, 0))
            port: int = s.getsockname()[1]
            return port

    @staticmethod
    def _transport(
        port: int, sleep: Callable[[float], None], max_retries: int = 3
    ) -> Transport:
        return Transport(
            url=URL(host=_HOST, port=port),
            instrumentation=NOOP,
            registry=create_registry(),
            max_retries=max_retries,
            sleep=sleep,
        )

    @pytest.mark.parametrize(("max_retries", "expected"), [(0, []), (3, [1, 1, 1])])
    def test_wait(self, max_retries: int, expected: list[float]) -> None:
        """Should wait a second before each retry of a refused connection."""
        waits: list[float] = []
        client = self._transport(self._closed_port(), waits.append, max_retries)
        with pytest.raises(Unreachable):
            client.unary.send("/label/create", Empty(), Empty)
        assert waits == expected

    def test_wait_stream(self) -> None:
        """Should wait between the retries of a streamed response."""
        waits: list[float] = []
        client = self._transport(self._closed_port(), waits.append)
        with (
            pytest.raises(Unreachable),
            client.file_transport.stream("/export", Empty(), accept="text/csv"),
        ):
            pass
        assert waits == [1, 1, 1]

    def test_core_restart(self) -> None:
        """Should send the request once the Core listens again, on a route that is not
        replayable."""
        port = self._closed_port()
        servers: list[HTTPServer] = []
        waits: list[float] = []

        def sleep(seconds: float) -> None:
            waits.append(seconds)
            if len(waits) == 2:
                servers.append(_serve(port, _EmptyHandler))

        client = self._transport(port, sleep)
        try:
            assert client.unary.send("/label/create", Empty(), Empty) == Empty()
        finally:
            for server in servers:
                server.shutdown()
                server.server_close()
        assert waits == [1, 1]

    def test_no_retry(self) -> None:
        """Should send a request once, with no wait, through unary_no_retry."""
        waits: list[float] = []
        client = self._transport(self._closed_port(), waits.append)
        with pytest.raises(Unreachable, match="Cannot reach Core at"):
            client.unary_no_retry.send("/label/create", Empty(), Empty)
        assert waits == []

    def test_wait_is_not_clock_skew(self) -> None:
        """Should leave the waits of a login out of the clock skew of the check that
        needed it."""
        port = self._closed_port()
        clock = [Timestamp(TimeSpan.HOUR)]
        servers: list[HTTPServer] = []

        class Handler(_EmptyHandler):
            @override
            def body(self) -> bytes:
                res = connection._CheckResponse(node_time=clock[0])
                return res.model_dump_json().encode()

        def sleep(seconds: float) -> None:
            clock[0] = clock[0] + TimeSpan.from_seconds(seconds)
            if clock[0] == TimeSpan.HOUR + TimeSpan.SECOND * 3:
                servers.append(_serve(port, Handler))

        client = self._transport(port, sleep)

        def log_in(ctx: Context, next_: Next) -> Context:
            if "/auth/" not in ctx.target:
                client.unary.send("/auth/session/create", Empty(), Empty)
            return next_(ctx)

        client.use(log_in)
        try:
            checker = connection.Checker(
                client=client.unary_no_retry, now=lambda: clock[0]
            )
            checker.stop()
        finally:
            for server in servers:
                server.shutdown()
                server.server_close()
        assert len(servers) == 1
        assert checker.state.status == "connected"
        assert checker.state.clock_skew == TimeSpan(0)
        assert checker.state.clock_skew_exceeded is False


class TestSocketOptions:
    def test_keep_alive(self, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should probe a connection with no traffic, so a wait with no read timeout
        ends when the network is gone."""
        names = ("TCP_KEEPIDLE", "TCP_KEEPALIVE")
        idle = next(getattr(socket, name) for name in names if hasattr(socket, name))
        found: list[tuple[bool, int]] = []
        connect = HTTPConnection.connect

        def record(conn: HTTPConnection) -> None:
            connect(conn)
            assert conn.sock is not None
            on = conn.sock.getsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE) != 0
            found.append((on, conn.sock.getsockopt(socket.IPPROTO_TCP, idle)))

        monkeypatch.setattr(HTTPConnection, "connect", record)
        server = _serve(0, _EmptyHandler)
        client = Transport(
            url=URL(host=_HOST, port=server.server_address[1]),
            instrumentation=NOOP,
            registry=create_registry(),
        )
        try:
            client.no_read_timeout.send("/label/create", Empty(), Empty)
        finally:
            server.shutdown()
            server.server_close()
        assert found == [(True, 60)]


class TestReplayingUnaryClient:
    """The retry of a request that the Core may have received."""

    @staticmethod
    def _open(
        errors: list[Exception | None], allowed: str = ""
    ) -> tuple[transport._ReplayingUnaryClient, MockUnaryClient, list[float]]:
        base = MockUnaryClient(
            responses=[Empty()] * len(errors), response_errors=list(errors)
        )
        waits: list[float] = []
        client = transport._ReplayingUnaryClient(
            base, lambda target, _params: target == allowed, 3, waits.append
        )
        return client, base, waits

    @pytest.mark.parametrize(
        "error",
        [
            Unreachable(message="reset"),
            Timeout("no answer"),
            Interrupted("stopped"),
        ],
    )
    def test_resend_allowed(self, error: Exception) -> None:
        """Should send a request again when the target allows it."""
        client, base, waits = self._open([error, None], allowed="/label/retrieve")
        assert client.send("/label/retrieve", Empty(), Empty) == Empty()
        assert len(base.requests) == 2
        assert waits == [0.1]

    def test_no_resend_not_allowed(self) -> None:
        """Should not send a request again when the target is not allowed."""
        client, base, waits = self._open([Unreachable(message="reset"), None])
        with pytest.raises(Unreachable):
            client.send("/label/create", Empty(), Empty)
        assert len(base.requests) == 1
        assert waits == []

    def test_no_resend_other_error(self) -> None:
        """Should not send a request again after an error from the Core."""
        client, base, _ = self._open(
            [ValueError("bad request"), None], allowed="/label/retrieve"
        )
        with pytest.raises(ValueError, match="bad request"):
            client.send("/label/retrieve", Empty(), Empty)
        assert len(base.requests) == 1

    def test_bounded_backoff(self) -> None:
        """Should double the wait between retries and stop after max_retries."""
        errors: list[Exception | None] = [Unreachable(message="reset")] * 5
        client, base, waits = self._open(errors, allowed="/label/retrieve")
        with pytest.raises(Unreachable):
            client.send("/label/retrieve", Empty(), Empty)
        assert len(base.requests) == 4
        assert waits == pytest.approx([0.1, 0.2, 0.4])

    def test_resend_keyed_create_with_key(self) -> None:
        """Should send a keyed create again only when it carries an idempotency
        key."""
        replayable = connection.Replayable()
        replayable.update(
            "a" * 16, [connection.Route(path="/label/create", keyed=True)]
        )
        for params, sent in [(None, 1), ({"Idempotency-Key": '"k"'}, 2)]:
            base = MockUnaryClient(
                responses=[Empty(), Empty()],
                response_errors=[Unreachable(message="reset"), None],
            )
            client = transport._ReplayingUnaryClient(
                base, replayable.allows, 3, lambda _: None
            )
            if params is None:
                with pytest.raises(Unreachable):
                    client.send("/label/create", Empty(), Empty)
            else:
                client.send("/label/create", Empty(), Empty, params=params)
            assert len(base.requests) == sent

    def test_resend_keyed_create_in_progress(self) -> None:
        """Should send a keyed create again while an earlier send still runs."""
        base = MockUnaryClient(
            responses=[Empty(), Empty()],
            response_errors=[InProgressError("in progress"), None],
        )
        client = transport._ReplayingUnaryClient(
            base, lambda _t, params: params is not None, 3, lambda _: None
        )
        assert (
            client.send("/label/create", Empty(), Empty, params={"k": "v"}) == Empty()
        )
        assert len(base.requests) == 2

    def test_backoff_cap(self) -> None:
        """Should wait at most a second between retries."""
        base = MockUnaryClient(
            responses=[Empty()] * 8, response_errors=[Unreachable(message="reset")] * 8
        )
        waits: list[float] = []
        client = transport._ReplayingUnaryClient(
            base, lambda _t, _p: True, 7, waits.append
        )
        with pytest.raises(Unreachable):
            client.send("/label/retrieve", Empty(), Empty)
        assert waits == pytest.approx([0.1, 0.2, 0.4, 0.8, 1, 1, 1])

    def test_no_resend_after_connect_retries(self) -> None:
        """Should not send a request again after urllib3 spent its retries on opening
        the connection."""
        err = Unreachable(message="refused")
        err.__cause__ = Unreachable(message="refused")
        err.__cause__.__cause__ = MaxRetryError(
            HTTPConnectionPool(_HOST),
            "/",
            NewConnectionError(HTTPConnection(_HOST), "refused"),
        )
        client, base, waits = self._open([err, None], allowed="/label/retrieve")
        with pytest.raises(Unreachable):
            client.send("/label/retrieve", Empty(), Empty)
        assert len(base.requests) == 1
        assert waits == []

    def test_no_resend_after_proxy_connect_retries(self) -> None:
        """Should not send a request again after urllib3 spent its retries on opening
        the connection through a proxy."""
        err = Unreachable(message="refused")
        err.__cause__ = MaxRetryError(
            HTTPConnectionPool(_HOST),
            "/",
            ProxyError(
                "proxy refused", NewConnectionError(HTTPConnection(_HOST), "refused")
            ),
        )
        client, base, waits = self._open([err, None], allowed="/label/retrieve")
        with pytest.raises(Unreachable):
            client.send("/label/retrieve", Empty(), Empty)
        assert len(base.requests) == 1
        assert waits == []

    def test_negative_max_retries(self) -> None:
        """Should send a request once when max_retries is negative."""
        base = MockUnaryClient(
            responses=[Empty()], response_errors=[Unreachable(message="reset")]
        )
        client = transport._ReplayingUnaryClient(
            base, lambda _t, _p: True, -1, lambda _: None
        )
        with pytest.raises(Unreachable):
            client.send("/label/retrieve", Empty(), Empty)
        assert len(base.requests) == 1
