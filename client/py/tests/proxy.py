#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import socket
import threading

_CHUNK_SIZE = 65536
_UPGRADED = b"HTTP/1.1 101"


def _frame_end(buf: bytes, start: int) -> int | None:
    if len(buf) < start + 2:
        return None
    size, offset = buf[start + 1] & 0x7F, start + 2
    if size >= 126:
        width = 2 if size == 126 else 8
        if len(buf) < offset + width:
            return None
        size = int.from_bytes(buf[offset : offset + width])
        offset += width
    end = offset + size
    return end if len(buf) >= end else None


class _AfterOpen:
    """Drops a Core WebSocket stream right after its first message."""

    def __init__(self) -> None:
        self._buf = b""
        self._done = False
        self.stalled = False

    def feed(self, data: bytes) -> bytes:
        """Returns the bytes ready to forward, holding back a partial prefix."""
        if self._done:
            return data
        self._buf += data
        head_end = self._buf.find(b"\r\n\r\n")
        if head_end < 0:
            return b""
        if not self._buf.startswith(b"HTTP/1.1 101"):
            self._done = True
            return self._buf
        end = _frame_end(self._buf, head_end + 4)
        if end is None:
            return b""
        self._done = True
        self.stalled = True
        return self._buf[:end]


class _Pair:
    def __init__(
        self,
        downstream: socket.socket,
        upstream: socket.socket,
        after_open: _AfterOpen | None,
    ) -> None:
        self.downstream = downstream
        self.upstream = upstream
        self.after_open = after_open
        self.blackholed = False
        self.closed_by_client = False
        self.head = b""
        self.upgraded: bool | None = None


class Proxy:
    """A TCP proxy in front of the live Core that can silently kill connections
    without touching the Core. Point a client at `host` and `port`.

    :param stall_after_open: Blackholes every WebSocket connection right after the
    Core's first message.
    """

    # Windows takes about 2 s to refuse a connection, so a client that tried ::1
    # before an IPv4-only proxy would start each connection late.
    host = "127.0.0.1"
    port: int

    def __init__(
        self,
        host: str,
        port: int,
        stall_after_open: bool = False,
    ) -> None:
        self._target = (host, port)
        self._stalled_after_open = stall_after_open
        self._server = socket.create_server((self.host, 0))
        self._server.settimeout(0.05)
        self.port = self._server.getsockname()[1]
        # The thread that removes a pair under the lock is the only one that closes
        # its sockets: two threads closing one socket can close another socket's
        # reused file descriptor, or fail with EBADF, on free-threaded Python.
        self._pairs: set[_Pair] = set()
        self._lock = threading.Lock()
        self._closed = threading.Event()
        self._acceptor = threading.Thread(target=self._accept, daemon=True)
        self._acceptor.start()

    def _accept(self) -> None:
        while not self._closed.is_set():
            try:
                downstream, _ = self._server.accept()
            except TimeoutError:
                continue
            downstream.settimeout(None)
            pair = _Pair(
                downstream,
                socket.create_connection(self._target),
                _AfterOpen() if self._stalled_after_open else None,
            )
            with self._lock:
                self._pairs.add(pair)
            for src, dst in (
                (pair.downstream, pair.upstream),
                (pair.upstream, pair.downstream),
            ):
                threading.Thread(
                    target=self._forward, args=(pair, src, dst), daemon=True
                ).start()

    def _forward(self, pair: _Pair, src: socket.socket, dst: socket.socket) -> None:
        try:
            while data := src.recv(_CHUNK_SIZE):
                if src is pair.upstream and pair.upgraded is None:
                    pair.head += data
                    if len(pair.head) >= len(_UPGRADED):
                        pair.upgraded = pair.head.startswith(_UPGRADED)
                if src is pair.upstream and pair.after_open is not None:
                    data = pair.after_open.feed(data)
                # A blackholed client's writes are read and dropped so backpressure
                # never closes its socket.
                if not pair.blackholed:
                    dst.sendall(data)
                if pair.after_open is not None and pair.after_open.stalled:
                    with self._lock:
                        self._blackhole(pair)
        except OSError:
            pass
        with self._lock:
            if src is pair.downstream:
                pair.closed_by_client = True
            if pair.blackholed or pair not in self._pairs:
                return
            self._pairs.discard(pair)
        self._close(pair)

    @staticmethod
    def _close(pair: _Pair) -> None:
        for s in (pair.downstream, pair.upstream):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            s.close()

    @property
    def websockets(self) -> int:
        """The number of live WebSocket connections."""
        with self._lock:
            return sum(1 for p in self._pairs if p.upgraded)

    @property
    def blackholed_closed_by_client(self) -> int:
        """The number of blackholed connections whose client has closed its socket."""
        with self._lock:
            return sum(1 for p in self._pairs if p.blackholed and p.closed_by_client)

    def blackhole(self) -> int:
        """Kills the Core side of every live connection and holds the client side open
        and silent, modeling a half-open socket. New connections still forward.

        :returns: The number of connections blackholed.
        """
        with self._lock:
            pairs = [p for p in self._pairs if not p.blackholed]
            for pair in pairs:
                self._blackhole(pair)
        return len(pairs)

    def _blackhole(self, pair: _Pair) -> None:
        if pair.blackholed or pair not in self._pairs:
            return
        pair.blackholed = True
        pair.upstream.shutdown(socket.SHUT_RDWR)

    def close(self) -> None:
        """Closes every connection, blackholed ones included, and stops the proxy."""
        self._closed.set()
        self._acceptor.join()
        with self._lock:
            pairs = list(self._pairs)
            self._pairs.clear()
        for pair in pairs:
            self._close(pair)
        self._server.close()
