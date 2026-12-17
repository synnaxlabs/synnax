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
from collections.abc import Callable


def _shutdown(s: socket.socket) -> None:
    try:
        s.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass
    try:
        s.close()
    except OSError:
        pass


class SeverableProxy:
    """TCP proxy in front of a Core so cases can simulate Core downtime without
    touching the Core itself. Point the client at ``port``, then ``sever()`` and
    ``restore()`` the link, or ``stall()`` and ``resume()`` it."""

    def __init__(
        self,
        *,
        target_host: str = "localhost",
        target_port: int = 9090,
        listen_host: str = "127.0.0.1",
    ):
        """:param listen_host: The address the proxy listens on. Set it to an address
        on another network, so a remote Driver can dial the proxy."""
        self.target_host = target_host
        self.target_port = target_port
        self.listen_host = listen_host
        self._lock = threading.Lock()
        self._resumed = threading.Condition(self._lock)
        self._sockets: set[socket.socket] = set()
        self._listener: socket.socket | None = None
        self._severed = False
        self._stalled = False
        self._replaced: tuple[bytes, bytes] | None = None
        self._threads: set[threading.Thread] = set()
        self.port = self._listen(0)

    def _spawn(self, target: Callable[..., None], *args: object) -> None:
        thread = threading.Thread(
            target=target, args=args, name=target.__name__, daemon=True
        )
        with self._lock:
            # Drop dead threads, so a long-lived proxy does not keep them. Only close
            # drops a thread it has not seen exit, after it joins it.
            self._threads = {t for t in self._threads if t.is_alive()}
            # Start under the lock, so the set never holds a thread that did not
            # start.
            thread.start()
            self._threads.add(thread)

    def _listen(self, port: int) -> int:
        listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        listener.bind((self.listen_host, port))
        listener.listen()
        with self._lock:
            self._severed = False
        self._listener = listener
        self._spawn(self._accept_loop, listener)
        return int(listener.getsockname()[1])

    def _accept_loop(self, listener: socket.socket) -> None:
        while True:
            try:
                downstream, _ = listener.accept()
            except OSError:
                return
            with self._lock:
                live = not self._severed
                if live:
                    self._sockets.add(downstream)
            # A sever took its snapshot before this socket was registered, so nothing
            # else will ever close it.
            if not live:
                self._drop(downstream)
                continue
            self._spawn(self._bridge, downstream)

    def _bridge(self, downstream: socket.socket) -> None:
        # A stalled network carries no connect to the Core either.
        self._hold()
        try:
            upstream = socket.create_connection(
                (self.target_host, self.target_port), timeout=5
            )
        except OSError:
            self._drop(downstream)
            return
        # create_connection leaves its connect timeout on the socket, where it would
        # expire on a quiet stream and drop a healthy link.
        upstream.settimeout(None)
        with self._lock:
            live = not self._severed
            if live:
                self._sockets.add(upstream)
        if not live:
            self._drop(downstream, upstream)
            return
        self._spawn(self._pump, downstream, upstream)
        self._spawn(self._pump, upstream, downstream, True)

    def _pump(
        self, src: socket.socket, dst: socket.socket, replies: bool = False
    ) -> None:
        try:
            while data := src.recv(65536):
                self._hold()
                with self._lock:
                    replaced = self._replaced
                if replies and replaced is not None:
                    data = data.replace(*replaced)
                dst.sendall(data)
        except OSError:
            pass
        finally:
            # A stall passes no close through either.
            self._hold()
            self._drop(src, dst)

    def _hold(self) -> None:
        with self._resumed:
            self._resumed.wait_for(lambda: not self._stalled)

    def _drop(self, *socks: socket.socket) -> None:
        with self._lock:
            for s in socks:
                self._sockets.discard(s)
        for s in socks:
            _shutdown(s)

    def stall(self) -> None:
        """Forward no byte and no close on any connection until resume, as a silent
        network loss does. The proxy still accepts new connections, but does not
        connect them to the Core until resume."""
        with self._lock:
            self._stalled = True

    def resume(self) -> None:
        """Forward again on every connection, starting with the bytes held since
        stall."""
        with self._resumed:
            self._stalled = False
            self._resumed.notify_all()

    def replace(self, old: bytes, new: bytes) -> None:
        """Send new in place of each old in the bytes from the target, until keep. The
        link must not use TLS. An old that arrives in two chunks stays as it is.

        :raises ValueError: If the lengths differ, which would break the framing.
        """
        if len(old) != len(new):
            raise ValueError(f"{old!r} and {new!r} differ in length")
        with self._lock:
            self._replaced = (old, new)

    def keep(self) -> None:
        """Pass the bytes from the target as they are, which ends a replace."""
        with self._lock:
            self._replaced = None

    def sever(self) -> None:
        """Drop every live connection and refuse new ones, as if the Core died. Ends a
        stall."""
        listener, self._listener = self._listener, None
        if listener is not None:
            _shutdown(listener)
        with self._lock:
            self._severed = True
            socks, self._sockets = list(self._sockets), set()
        for s in socks:
            _shutdown(s)
        # Wake held pumps only once their sockets are closed, so none forwards a held
        # chunk.
        with self._resumed:
            self._stalled = False
            self._resumed.notify_all()

    def restore(self) -> None:
        """Accept connections again on the same port."""
        if self._listener is not None:
            return
        self._listen(self.port)

    def close(self) -> None:
        """Shut the proxy down for good. Returns once every thread of the proxy has
        exited."""
        self.sever()
        # A thread spawns its children before it exits, so the set is empty only
        # when no thread is left to spawn another.
        while True:
            with self._lock:
                threads = list(self._threads)
            if not threads:
                return
            for t in threads:
                t.join()
            with self._lock:
                self._threads.difference_update(threads)
