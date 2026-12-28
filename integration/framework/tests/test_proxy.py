#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import contextlib
import socket
import threading
import time
from collections.abc import Iterator

import psutil
import pytest

from framework.proxy import SeverableProxy


class Target:
    """An echo server that keeps each connection it accepts and the bytes it gets."""

    def __init__(self) -> None:
        self.listener = socket.create_server(("127.0.0.1", 0))
        self.port = int(self.listener.getsockname()[1])
        self.conns: list[socket.socket] = []
        self.received: list[bytes] = []
        self.closed = threading.Event()
        threading.Thread(target=self._serve, daemon=True).start()

    def _serve(self) -> None:
        while True:
            try:
                conn, _ = self.listener.accept()
            except OSError:
                return
            self.conns.append(conn)
            threading.Thread(target=self._echo, args=(conn,), daemon=True).start()

    def _echo(self, conn: socket.socket) -> None:
        try:
            with conn:
                while data := conn.recv(1024):
                    self.received.append(data)
                    conn.sendall(data)
        except OSError:
            pass
        finally:
            self.closed.set()


@pytest.fixture
def target() -> Iterator[Target]:
    t = Target()
    yield t
    t.listener.close()


@pytest.fixture
def proxy(target: Target) -> Iterator[SeverableProxy]:
    p = SeverableProxy(target_host="127.0.0.1", target_port=target.port)
    yield p
    p.close()


def _connect(proxy: SeverableProxy) -> socket.socket:
    return socket.create_connection(("127.0.0.1", proxy.port), timeout=5)


def _round_trip(conn: socket.socket, data: bytes) -> bytes:
    conn.sendall(data)
    return conn.recv(1024)


class TestSeverableProxy:
    """The proxy forwards to its target until severed, and again once restored."""

    def test_should_forward_to_the_target(self, proxy: SeverableProxy) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"

    def test_should_send_each_chunk_at_once(self, proxy: SeverableProxy) -> None:
        """Should turn off Nagle's algorithm on both sides of a link, which holds a
        small chunk until the peer acks the one before it."""
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            with proxy._lock:
                sockets = list(proxy._sockets)
            assert len(sockets) == 2
            for s in sockets:
                assert s.getsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY) != 0

    def test_should_count_the_replies_of_the_target(
        self, proxy: SeverableProxy
    ) -> None:
        assert proxy.replies == 0
        with _connect(proxy) as conn:
            for _ in range(2):
                assert _round_trip(conn, b"ping") == b"ping"
        assert proxy.replies == 2

    def test_should_drop_live_links_and_refuse_new_ones_when_severed(
        self, proxy: SeverableProxy
    ) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.sever()
            try:
                assert conn.recv(1024) == b""
            except ConnectionResetError:
                pass
        with pytest.raises(ConnectionRefusedError):
            _connect(proxy)

    def test_should_forward_again_on_the_same_port_when_restored(
        self, proxy: SeverableProxy
    ) -> None:
        port = proxy.port
        proxy.sever()
        proxy.restore()
        assert proxy.port == port
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"

    def test_should_hold_bytes_until_resumed_when_stalled(
        self, proxy: SeverableProxy
    ) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.stall()
            conn.sendall(b"held")
            _expect_silent(conn)
            proxy.resume()
            assert conn.recv(1024) == b"held"

    def test_should_accept_but_not_connect_new_links_when_stalled(
        self, proxy: SeverableProxy, target: Target
    ) -> None:
        proxy.stall()
        with _connect(proxy) as conn:
            conn.sendall(b"held")
            _expect_silent(conn)
            assert target.conns == []
            proxy.resume()
            assert conn.recv(1024) == b"held"
        assert len(target.conns) == 1

    def test_should_pass_no_close_through_when_stalled(
        self, proxy: SeverableProxy, target: Target
    ) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.stall()
            target.conns[0].shutdown(socket.SHUT_RDWR)
            _expect_silent(conn)
            proxy.resume()
            try:
                assert conn.recv(1024) == b""
            except ConnectionResetError:
                pass

    def test_should_drop_held_bytes_when_severed(
        self, proxy: SeverableProxy, target: Target
    ) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.stall()
            conn.sendall(b"held")
            _expect_silent(conn)
            proxy.sever()
            assert target.closed.wait(timeout=5)
            assert target.received == [b"ping"]

    def test_should_add_the_delay_to_a_round_trip(self, proxy: SeverableProxy) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.delay(0.3)
            start = time.monotonic()
            assert _round_trip(conn, b"slow") == b"slow"
            assert time.monotonic() - start >= 0.3
            proxy.delay(0)
            start = time.monotonic()
            assert _round_trip(conn, b"fast") == b"fast"
            assert time.monotonic() - start < 0.3

    def test_should_add_the_delay_to_a_connect(self, proxy: SeverableProxy) -> None:
        proxy.delay(0.3)
        start = time.monotonic()
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            # One round trip for the connect, and one for the bytes.
            assert time.monotonic() - start >= 0.6

    def test_should_keep_the_bandwidth_when_delayed(
        self, proxy: SeverableProxy
    ) -> None:
        """Should hold each chunk for its own delay, not one chunk after another."""
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.delay(0.4)
            start = time.monotonic()
            for i in range(10):
                conn.sendall(str(i).encode())
                # Keep the chunks apart, so that the proxy reads them one by one.
                time.sleep(0.02)
            got = b""
            while len(got) < 10:
                got += conn.recv(1024)
            assert got == b"0123456789"
            # One after another, the ten chunks would take 2 s in each direction.
            assert time.monotonic() - start < 1.5

    def test_should_send_no_faster_than_the_limit(self, proxy: SeverableProxy) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.limit(100_000)
            assert _round_trip(conn, b"pong") == b"pong"
            start = time.monotonic()
            conn.sendall(bytes(100_000))
            first = None
            got = 0
            while got < 100_000:
                data = conn.recv(65536)
                assert data != b""
                got += len(data)
                first = first or time.monotonic() - start
            assert time.monotonic() - start >= 1
            assert first is not None
            # The packets come one after another, not all at the end.
            assert first < 0.5

    def test_should_keep_the_order_when_a_delay_ends(
        self, proxy: SeverableProxy
    ) -> None:
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"
            proxy.delay(0.4)
            conn.sendall(b"first")
            time.sleep(0.05)
            proxy.delay(0)
            conn.sendall(b"second")
            got = b""
            while len(got) < 11:
                got += conn.recv(1024)
            assert got == b"firstsecond"

    def test_should_drop_a_link_whose_target_refuses(self) -> None:
        # The proxy takes its port before the target port is freed, so the OS cannot
        # give the proxy the target port. A proxy that dials itself never drops a link.
        proxy = SeverableProxy(target_host="127.0.0.1", target_port=0)
        with socket.create_server(("127.0.0.1", 0)) as closed:
            proxy.target_port = int(closed.getsockname()[1])
        try:
            with _connect(proxy) as conn:
                _expect_closed(conn)
        finally:
            proxy.close()

    def test_should_stop_every_thread_when_closed(self) -> None:
        """Should leave no thread behind once close returns."""
        # A listener with no accept thread completes connects from its backlog, so
        # the proxy is the only code here that starts threads.
        with socket.create_server(("127.0.0.1", 0)) as target:
            baseline = threading.active_count()
            proxy = SeverableProxy(
                target_host="127.0.0.1", target_port=target.getsockname()[1]
            )
            conns = [_connect(proxy) for _ in range(3)]
            proxy.stall()
            conns.append(_connect(proxy))
            for conn in conns:
                conn.sendall(b"ping")
            proxy.close()
            assert threading.active_count() == baseline
            for conn in conns:
                conn.close()

    def test_should_drop_a_link_held_by_a_stall_when_severed(
        self, proxy: SeverableProxy, target: Target
    ) -> None:
        proxy.stall()
        with _connect(proxy) as conn:
            conn.sendall(b"held")
            _expect_silent(conn)
            proxy.sever()
            _expect_closed(conn)
            # The held link connects to the target once the stall ends, then drops.
            assert target.closed.wait(timeout=5)
            assert target.received == []

    def test_should_drop_a_link_accepted_after_a_sever(
        self, proxy: SeverableProxy
    ) -> None:
        proxy.sever()
        listener = socket.create_server(("127.0.0.1", 0))
        conn = socket.create_connection(listener.getsockname(), timeout=5)
        loop = threading.Thread(
            target=proxy._accept_loop, args=(listener,), daemon=True
        )
        loop.start()
        try:
            _expect_closed(conn)
        finally:
            conn.close()
            # Linux wakes a blocked accept only on a shutdown, not on a close.
            with contextlib.suppress(OSError):
                listener.shutdown(socket.SHUT_RDWR)
            listener.close()
            loop.join(timeout=5)
        assert not loop.is_alive()

    def test_should_end_a_stall_when_severed(self, proxy: SeverableProxy) -> None:
        proxy.stall()
        proxy.sever()
        proxy.restore()
        with _connect(proxy) as conn:
            assert _round_trip(conn, b"ping") == b"ping"

    def test_should_listen_on_the_listen_host(self, target: Target) -> None:
        host = _external_host()
        if host is None:
            pytest.skip("the host has no IPv4 address off loopback")
        proxy = SeverableProxy(
            target_host="127.0.0.1", target_port=target.port, listen_host=host
        )
        try:
            assert proxy._listener is not None
            assert proxy._listener.getsockname()[0] == host
            with socket.create_connection((host, proxy.port), timeout=5) as conn:
                assert _round_trip(conn, b"ping") == b"ping"
        finally:
            proxy.close()

    def test_should_replace_bytes_from_the_target(
        self, proxy: SeverableProxy, target: Target
    ) -> None:
        """Should change the replies of the target, but not the requests, until keep."""
        proxy.replace(b"0.2.0", b"0.1.0")
        with socket.create_connection(("127.0.0.1", proxy.port)) as s:
            s.sendall(b"v0.2.0")
            assert s.recv(64) == b"v0.1.0"
            assert target.received == [b"v0.2.0"]
            proxy.keep()
            s.sendall(b"v0.2.0")
            assert s.recv(64) == b"v0.2.0"

    def test_should_refuse_to_replace_with_another_length(
        self, proxy: SeverableProxy
    ) -> None:
        """Should raise when the new bytes would break the framing."""
        with pytest.raises(ValueError, match="differ in length"):
            proxy.replace(b"0.2.0", b"0.10.0")


def _external_host() -> str | None:
    """Returns an IPv4 address of the host off loopback, or None."""
    for addrs in psutil.net_if_addrs().values():
        for addr in addrs:
            if addr.family == socket.AF_INET and not addr.address.startswith("127."):
                return str(addr.address)
    return None


def _expect_closed(conn: socket.socket) -> None:
    try:
        assert conn.recv(1024) == b""
    except ConnectionResetError:
        pass


def _expect_silent(conn: socket.socket) -> None:
    conn.settimeout(0.3)
    with pytest.raises(TimeoutError):
        conn.recv(1024)
    conn.settimeout(5)
