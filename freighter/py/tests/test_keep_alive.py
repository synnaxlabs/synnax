#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import threading
import time
from collections.abc import Iterator
from typing import Any

import pytest
from websockets.asyncio.client import ClientConnection as AsyncClientConnection
from websockets.exceptions import ConnectionClosedError
from websockets.frames import Frame, Opcode
from websockets.server import ServerProtocol
from websockets.sync.client import ClientConnection as SyncClientConnection
from websockets.sync.server import ServerConnection

from freighter import (
    EOF,
    URL,
    Empty,
    KeepAlive,
    ReceiveOverflow,
    Unreachable,
    websocket,
)
from freighter.keep_alive import Liveness
from freighter.websocket import (
    AsyncWebsocketClient,
    AsyncWebsocketStream,
    Message,
    SyncWebsocketStream,
    WebsocketClient,
)
from x.codec import JSONCodec
from x.exceptions import Registry

from .ws_server import serve_in_thread

_INTERVAL = 0.05
_TIMEOUT = 1.0
_KEEP_ALIVE = KeepAlive(interval=_INTERVAL, timeout=_TIMEOUT)
# How long an overdue stream waits for its next message before it fails, and how long
# each of its waits lasts.
STALL_GRACE = 0.5
_WAIT = 0.1
# The caller's timeout for each read of an overdue stream.
_POLL = 0.05
_CODEC = JSONCodec()
_DATA = _CODEC.encode(Message[Empty](type="data", payload=Empty()))
_OPEN = _CODEC.encode(Message[Empty](type="open", payload=Empty()))
_CLOSE = _CODEC.encode(Message[Empty](type="close", payload=Empty()))


class _Server:
    """Plays a Freighter server that sends keep-alives on request. Clear `live` to stall
    the link: the server stops sending but keeps the socket open."""

    def __init__(self) -> None:
        self.live = threading.Event()
        self.live.set()
        self.keep_alive_query = ""
        self.data_count = 0
        self.closes = False
        self.sends_parts = False
        self.opened = threading.Event()
        # When the server sent its last keep-alive, by time.monotonic.
        self.sent_at = 0.0

    def handle(self, ws: ServerConnection) -> None:
        assert ws.request is not None
        path = ws.request.path
        self.keep_alive_query = path.partition("?")[2]
        start = time.monotonic_ns()
        sends_keep_alives = "keep_alive" in self.keep_alive_query

        def keep_alive() -> None:
            now = time.monotonic_ns()
            self.sent_at = now / 1e9
            ws.send(f'{{"type":"keep_alive","elapsed":{now - start}}}')

        if sends_keep_alives:
            keep_alive()
        ws.send(_OPEN)
        self.opened.set()
        for _ in range(self.data_count):
            ws.send(_DATA)
        if self.sends_parts:
            third = len(_DATA) // 3
            for part in (_DATA[:third], _DATA[third : 2 * third]):
                ws.send('{"type":"part"}')
                ws.send(part)
                keep_alive()
            ws.send(_DATA[2 * third :])
        if self.closes:
            ws.send(_CLOSE)
            return
        while True:
            if self.live.is_set() and sends_keep_alives:
                try:
                    keep_alive()
                except ConnectionClosedError:
                    return
            try:
                ws.recv(_INTERVAL)
                return
            except TimeoutError:
                continue
            except ConnectionClosedError:
                return


@pytest.fixture
def server() -> Iterator[tuple[URL, _Server]]:
    s = _Server()

    with serve_in_thread(s.handle, "127.0.0.1") as url:
        yield url, s


def _sync(url: URL, keep_alive: KeepAlive = _KEEP_ALIVE, **kw: Any) -> WebsocketClient:
    return WebsocketClient(
        encoder=_CODEC, registry=Registry(), base_url=url, keep_alive=keep_alive, **kw
    )


def _withhold_pongs(monkeypatch: pytest.MonkeyPatch, s: _Server) -> None:
    """Withholds the pongs of the server once it sends the open ack."""
    send_frame = ServerProtocol.send_frame

    def without_pongs(self: ServerProtocol, frame: Frame) -> None:
        if frame.opcode is not Opcode.PONG or not s.opened.is_set():
            send_frame(self, frame)

    monkeypatch.setattr(ServerProtocol, "send_frame", without_pongs)


def _hold_open_until_ping(monkeypatch: pytest.MonkeyPatch) -> None:
    """Holds the open ack until the client sends its first ping."""
    pinged = threading.Event()
    ping = SyncClientConnection.ping
    next_ = SyncWebsocketStream._next

    def ping_and_signal(self: SyncClientConnection, *args: Any, **kw: Any) -> Any:
        pong_received = ping(self, *args, **kw)
        pinged.set()
        return pong_received

    def held_next(self: SyncWebsocketStream[Any, Any], timeout: float | None) -> bytes:
        data = next_(self, timeout)
        assert pinged.wait(_TIMEOUT)
        return data

    monkeypatch.setattr(SyncClientConnection, "ping", ping_and_signal)
    monkeypatch.setattr(SyncWebsocketStream, "_next", held_next)


def _hold_async_open_until_ping(monkeypatch: pytest.MonkeyPatch) -> None:
    """Holds the open ack until the client sends its first ping."""
    pinged = asyncio.Event()
    ping = AsyncClientConnection.ping
    next_ = AsyncWebsocketStream._next

    async def ping_and_signal(
        self: AsyncClientConnection, *args: Any, **kw: Any
    ) -> Any:
        pong_received = await ping(self, *args, **kw)
        pinged.set()
        return pong_received

    async def held_next(
        self: AsyncWebsocketStream[Any, Any], end: float | None
    ) -> bytes:
        data = await next_(self, end)
        async with asyncio.timeout(_TIMEOUT):
            await pinged.wait()
        return data

    monkeypatch.setattr(AsyncClientConnection, "ping", ping_and_signal)
    monkeypatch.setattr(AsyncWebsocketStream, "_next", held_next)


def _async(
    url: URL, keep_alive: KeepAlive = _KEEP_ALIVE, **kw: Any
) -> AsyncWebsocketClient:
    return AsyncWebsocketClient(
        encoder=_CODEC, registry=Registry(), base_url=url, keep_alive=keep_alive, **kw
    )


def _end_grace_wait_early(
    monkeypatch: pytest.MonkeyPatch, stream: Any
) -> threading.Event:
    """Ends the first wait of the stall grace at once, as a timed wait on Windows can
    end before its timeout. The returned event sets once the wait ends early.
    """
    recv = stream._internal.recv
    woke = threading.Event()

    def early(timeout: float | None = None) -> Any:
        if not woke.is_set() and stream._liveness.overdue():
            woke.set()
            raise TimeoutError
        return recv(timeout)

    monkeypatch.setattr(stream._internal, "recv", early)
    return woke


def _end_async_grace_wait_early(
    monkeypatch: pytest.MonkeyPatch, stream: Any
) -> threading.Event:
    """Ends the first wait of the stall grace at once, as an asyncio timer on Windows
    can fire before its timeout. The returned event sets once the wait ends early.
    """
    recv_within = websocket._recv_within
    woke = threading.Event()

    async def early(ws: Any, wait: float | None) -> Any:
        if not woke.is_set() and stream._liveness.overdue():
            woke.set()
            raise TimeoutError
        return await recv_within(ws, wait)

    monkeypatch.setattr(websocket, "_recv_within", early)
    return woke


class TestConfig:
    def test_query(self) -> None:
        """Should ask for keep-alives at the interval in nanoseconds."""
        assert KeepAlive(interval=2).query() == "?freighterctxkeep_alive=2000000000"

    def test_zero_interval(self) -> None:
        """Should ask for no keep-alives at a zero interval."""
        assert KeepAlive(interval=0).query() == ""

    def test_default_timeout(self) -> None:
        """Should default the timeout to three intervals."""
        assert KeepAlive(interval=2).limit == 6

    @pytest.mark.parametrize("timeout", [0, float("inf")])
    def test_no_limit(self, timeout: float) -> None:
        """Should set no limit for a zero or infinite timeout."""
        assert KeepAlive(interval=2, timeout=timeout).limit is None

    def test_negative_interval(self) -> None:
        """Should reject a negative interval."""
        with pytest.raises(ValueError, match="negative"):
            KeepAlive(interval=-1)

    def test_negative_timeout(self) -> None:
        """Should reject a negative timeout."""
        with pytest.raises(ValueError, match="negative"):
            KeepAlive(interval=2, timeout=-1)

    def test_sub_nanosecond_interval(self) -> None:
        """Should reject an interval that rounds to no keep-alives."""
        with pytest.raises(ValueError, match="under 1ns"):
            KeepAlive(interval=1e-10)

    def test_timeout_not_longer(self) -> None:
        """Should reject a timeout that is not longer than the interval."""
        with pytest.raises(ValueError, match="longer than the interval"):
            KeepAlive(interval=2, timeout=2)


class _Clock:
    def __init__(self) -> None:
        self.now = 1000.0

    def __call__(self) -> float:
        return self.now


def _keep_alive(elapsed: float) -> str:
    return f'{{"type":"keep_alive","elapsed":{round(elapsed * 1e9)}}}'


class _Link:
    """Plays the connection of an overdue stream on a fake clock. Each wait takes the
    next step: the seconds that pass while no message comes, or a message. After the
    last step, no message comes and each wait ends on time.
    """

    def __init__(self, stream: Any, *steps: float | str | bytes) -> None:
        self.waits: list[float] = []
        self._steps = list(steps)
        self._clock = _Clock()
        stream._liveness = Liveness(_KEEP_ALIVE, "", self._clock)
        stream._liveness.receive(_keep_alive(0))
        self._clock.now += _TIMEOUT

    def recv(self, timeout: float) -> str | bytes:
        self.waits.append(timeout)
        step = self._steps.pop(0) if self._steps else timeout
        if isinstance(step, float):
            self._clock.now += step
            raise TimeoutError
        return step

    async def recv_within(self, _: Any, wait: float) -> str | bytes:
        return self.recv(wait)


# A process that stands still for this long uses up the time of every wait.
_STOP = 10 * STALL_GRACE


class TestLiveness:
    def test_unarmed(self) -> None:
        """Should set no deadline before the first keep-alive."""
        assert Liveness(KeepAlive(interval=1), "", _Clock()).remaining() is None

    def test_smallest_offset(self) -> None:
        """Should age keep-alives by the fastest delivery seen, so a slow first
        delivery does not make later ones look old."""
        clock = _Clock()
        liveness = Liveness(KeepAlive(interval=1), "", clock)
        liveness.receive(_keep_alive(0))
        clock.now += 1
        liveness.receive(_keep_alive(1.5))
        assert liveness.remaining() == pytest.approx(3)

    def test_late_keep_alive(self) -> None:
        """Should age a keep-alive read late by when the server sent it."""
        clock = _Clock()
        liveness = Liveness(KeepAlive(interval=1), "", clock)
        liveness.receive(_keep_alive(0))
        clock.now += 10
        liveness.receive(_keep_alive(1))
        remaining = liveness.remaining()
        assert remaining is not None
        assert remaining == pytest.approx(-6, abs=0.1)

    def test_text_message(self) -> None:
        """Should reject a text message that is not a keep-alive."""
        liveness = Liveness(KeepAlive(interval=1), "", _Clock())
        with pytest.raises(ValueError, match="unexpected text message"):
            liveness.receive('{"type":"data"}')


class TestSyncStream:
    def test_request(self, server: tuple[URL, _Server]) -> None:
        """Should ask the server for keep-alives at the interval."""
        url, s = server
        stream = _sync(url).stream("/", Empty, Empty)
        assert s.keep_alive_query == "freighterctxkeep_alive=50000000"
        stream.close_send()

    def test_healthy(self, server: tuple[URL, _Server]) -> None:
        """Should leave a healthy silent stream open past the timeout."""
        url, _ = server
        stream = _sync(url).stream("/", Empty, Empty)
        with pytest.raises(TimeoutError):
            stream.receive(timeout=_TIMEOUT * 3)
        stream.close_send()

    def test_stall(self, server: tuple[URL, _Server]) -> None:
        """Should raise Unreachable once the timeout and grace pass after the link
        stalls."""
        url, s = server
        stream = _sync(url).stream("/", Empty, Empty)
        s.live.clear()
        with pytest.raises(Unreachable, match="no keep-alive"):
            stream.receive()
        assert time.monotonic() - s.sent_at >= _TIMEOUT + STALL_GRACE
        with pytest.raises(Unreachable):
            stream.receive()

    def test_received_keep_alives(self, server: tuple[URL, _Server]) -> None:
        """Should not count a keep-alive as a response."""
        url, _ = server
        stream = _sync(url).stream("", Empty, Empty)
        end = time.monotonic() + 5 * _INTERVAL
        while time.monotonic() < end:
            assert not stream.received()
            time.sleep(_INTERVAL / 5)
        stream.close()

    def test_received_stall(self, server: tuple[URL, _Server]) -> None:
        """Should return True once the link stalls, so that receive raises."""
        url, s = server
        stream = _sync(url).stream("", Empty, Empty)
        s.live.clear()
        deadline = time.monotonic() + 10 * _TIMEOUT
        while not stream.received():
            assert time.monotonic() < deadline, "the stream reported no stall"
            time.sleep(_POLL)
        with pytest.raises(Unreachable):
            stream.receive()
        assert not stream.received()

    def test_stall_early_wake(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should wait out the whole grace when a wait in it ends early."""
        url, s = server
        stream = _sync(url).stream("/", Empty, Empty)
        woke = _end_grace_wait_early(monkeypatch, stream)
        s.live.clear()
        with pytest.raises(Unreachable, match="no keep-alive"):
            stream.receive()
        assert woke.is_set()
        assert time.monotonic() - s.sent_at >= _TIMEOUT + STALL_GRACE

    def test_process_stop(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should not fail a healthy overdue stream when the process stands still during
        a wait."""
        stream = _sync(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, _STOP, _keep_alive(_TIMEOUT + _STOP), _DATA)
        monkeypatch.setattr(stream._internal, "recv", link.recv)
        assert stream.receive() == Empty()
        stream.close()

    def test_grace_waits(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should fail an overdue stream after five waits in a row bring no message."""
        stream = _sync(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, _WAIT, _WAIT, _DATA)
        monkeypatch.setattr(stream._internal, "recv", link.recv)
        with pytest.raises(Unreachable, match="no keep-alive"):
            stream.receive()
        assert link.waits == pytest.approx([_WAIT] * 8)

    def test_received_process_stop(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should not fail a healthy overdue stream when the process stands still
        between two calls."""
        stream = _sync(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, 0.0, _STOP, _keep_alive(_TIMEOUT + _STOP), _DATA)
        monkeypatch.setattr(stream._internal, "recv", link.recv)
        assert [stream.received() for _ in range(3)] == [False, False, True]
        assert stream.receive() == Empty()
        stream.close()

    def test_received_grace(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should count calls in quick succession as one wait, and fail an overdue
        stream once five waits pass."""
        stream = _sync(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, *[0.0] * 20, *[_WAIT] * 5)
        monkeypatch.setattr(stream._internal, "recv", link.recv)
        assert not any(stream.received() for _ in range(24))
        assert stream.received()
        assert set(link.waits) == {0}
        with pytest.raises(Unreachable):
            stream.receive()

    def test_slow_caller(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should fail an overdue stream at the sixth look of a caller, such as a
        writer, that looks once per second and never waits."""
        stream = _sync(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, *[1.0] * 6)
        monkeypatch.setattr(stream._internal, "recv", link.recv)
        for _ in range(5):
            with pytest.raises(TimeoutError):
                stream.receive(timeout=0)
        with pytest.raises(Unreachable, match="no keep-alive"):
            stream.receive(timeout=0)
        assert max(link.waits) <= 0

    def test_slow_caller_keep_alive(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should start the count again when a keep-alive arrives between two looks of a
        caller that never waits."""
        stream = _sync(server[0]).stream("/", Empty, Empty)
        # The fourth look, 3 s past the deadline, reads the keep-alive.
        keep_alive = _keep_alive(_TIMEOUT + 3)
        link = _Link(stream, *[1.0] * 3, keep_alive, *[1.0] * 7)
        monkeypatch.setattr(stream._internal, "recv", link.recv)
        for _ in range(4 + 5):
            with pytest.raises(TimeoutError):
                stream.receive(timeout=0)
        with pytest.raises(Unreachable, match="no keep-alive"):
            stream.receive(timeout=0)
        assert max(link.waits) <= 0

    def test_paused_reader(self, server: tuple[URL, _Server]) -> None:
        """Should not fail a healthy stream whose reader pauses past the timeout."""
        url, s = server
        s.data_count = 100
        stream = _sync(url).stream("/", Empty, Empty)
        time.sleep(_TIMEOUT * 3)
        for _ in range(100):
            stream.receive(timeout=1)
        stream.close_send()

    def test_stall_while_paused(self, server: tuple[URL, _Server]) -> None:
        """Should fail the first read when the link stalled while the reader paused,
        even though the keep-alives queued before the stall arrive late. Ageing them by
        their receipt would return the queued data."""
        url, s = server
        s.data_count = 100
        stream = _sync(url).stream("/", Empty, Empty)
        time.sleep(_TIMEOUT)
        s.live.clear()
        time.sleep(_TIMEOUT * 2)
        with pytest.raises(Unreachable, match="no keep-alive"):
            stream.receive()

    def test_overflow_while_paused(self, server: tuple[URL, _Server]) -> None:
        """Should fail the first read when the messages that it reads ahead pass the
        limit."""
        url, s = server
        s.data_count = 100
        stream = _sync(url, receive_limit=len(_DATA) * 10).stream("/", Empty, Empty)
        s.live.clear()
        time.sleep(_TIMEOUT + 0.1)
        with pytest.raises(ReceiveOverflow):
            stream.receive()

    def test_close_while_paused(self, server: tuple[URL, _Server]) -> None:
        """Should return the held messages, then the close, when the server closes
        the stream while the reader pauses."""
        url, s = server
        s.data_count = 20
        s.closes = True
        stream = _sync(url).stream("/", Empty, Empty)
        time.sleep(_TIMEOUT * 2)
        for _ in range(20):
            stream.receive(timeout=1)
        with pytest.raises(EOF):
            stream.receive(timeout=1)

    def test_caller_timeout_while_overdue(self, server: tuple[URL, _Server]) -> None:
        """Should keep the caller's timeout on an overdue stream, and still fail it
        within the grace period."""
        url, s = server
        stream = _sync(url).stream("/", Empty, Empty)
        s.live.clear()
        time.sleep(_TIMEOUT + 0.1)
        polls = 0
        with pytest.raises(Unreachable):
            while True:
                with pytest.raises(TimeoutError):
                    stream.receive(timeout=_POLL)
                polls += 1
        # Each poll spends at least its timeout of the grace, which holds across reads.
        assert 1 < polls <= round(STALL_GRACE / _POLL)

    def test_keep_alive_between_parts(self, server: tuple[URL, _Server]) -> None:
        """Should join a message whose parts have keep-alives between them."""
        url, s = server
        s.sends_parts = True
        stream = _sync(url).stream("/", Empty, Empty)
        assert stream.receive(timeout=1) == Empty()
        stream.close_send()

    def test_no_keep_alives(self, server: tuple[URL, _Server]) -> None:
        """Should leave a stream open when the server sends no keep-alives."""
        url, s = server
        s.live.clear()
        stream = _sync(url, KeepAlive(interval=0)).stream("/", Empty, Empty)
        with pytest.raises(TimeoutError):
            stream.receive(timeout=_TIMEOUT * 3)
        stream.close_send()

    def test_with_codec(self, server: tuple[URL, _Server]) -> None:
        """Should keep the keep-alive in a client with another codec."""
        url, s = server
        stream = _sync(url).with_codec(JSONCodec()).stream("/", Empty, Empty)
        assert s.keep_alive_query == "freighterctxkeep_alive=50000000"
        stream.close_send()

    def test_ping_timeout_dropped(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should ignore the ping timeout when the server sends keep-alives, also for
        a ping sent before the client reads the open ack."""
        url, s = server
        _withhold_pongs(monkeypatch, s)
        _hold_open_until_ping(monkeypatch)
        client = _sync(url, ping_interval=0.05, ping_timeout=0.5)
        stream = client.stream("/", Empty, Empty)
        with pytest.raises(TimeoutError):
            stream.receive(timeout=_TIMEOUT)
        stream.close_send()

    def test_ping_without_keep_alives(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should keep the ping timeout when the server sends no keep-alives."""
        url, s = server
        _withhold_pongs(monkeypatch, s)
        client = WebsocketClient(
            encoder=_CODEC,
            registry=Registry(),
            base_url=url,
            keep_alive=KeepAlive(interval=0),
            ping_interval=0.05,
            ping_timeout=0.1,
        )
        stream = client.stream("/", Empty, Empty)
        with pytest.raises(ConnectionClosedError):
            stream.receive(timeout=_TIMEOUT * 2)


@pytest.mark.asyncio
class TestAsyncStream:
    async def test_stall(self, server: tuple[URL, _Server]) -> None:
        """Should raise Unreachable once the timeout and grace pass after the link
        stalls."""
        url, s = server
        stream = await _async(url).stream("/", Empty, Empty)
        s.live.clear()
        with pytest.raises(Unreachable, match="no keep-alive"):
            await stream.receive()
        assert time.monotonic() - s.sent_at >= _TIMEOUT + STALL_GRACE

    async def test_stall_early_wake(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should wait out the whole grace when a wait in it ends early."""
        url, s = server
        stream = await _async(url).stream("/", Empty, Empty)
        woke = _end_async_grace_wait_early(monkeypatch, stream)
        s.live.clear()
        with pytest.raises(Unreachable, match="no keep-alive"):
            await stream.receive()
        assert woke.is_set()
        assert time.monotonic() - s.sent_at >= _TIMEOUT + STALL_GRACE

    async def test_process_stop(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should not fail a healthy overdue stream when the process stands still during
        a wait."""
        stream = await _async(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, _STOP, _keep_alive(_TIMEOUT + _STOP), _DATA)
        monkeypatch.setattr(websocket, "_recv_within", link.recv_within)
        assert await stream.receive() == Empty()
        await stream.close()

    async def test_grace_waits(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should fail an overdue stream after five waits in a row bring no message."""
        stream = await _async(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, _WAIT, _WAIT, _DATA)
        monkeypatch.setattr(websocket, "_recv_within", link.recv_within)
        with pytest.raises(Unreachable, match="no keep-alive"):
            await stream.receive()
        assert link.waits == pytest.approx([_WAIT] * 8)

    async def test_slow_caller(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should fail an overdue stream at the sixth look of a caller, such as a
        writer, that looks once per second and never waits."""
        stream = await _async(server[0]).stream("/", Empty, Empty)
        link = _Link(stream, *[1.0] * 6)
        monkeypatch.setattr(websocket, "_recv_within", link.recv_within)
        for _ in range(5):
            with pytest.raises(TimeoutError):
                await stream.receive(timeout=0)
        with pytest.raises(Unreachable, match="no keep-alive"):
            await stream.receive(timeout=0)
        assert max(link.waits) <= 0

    async def test_paused_reader(self, server: tuple[URL, _Server]) -> None:
        """Should not fail a healthy stream whose loop blocks past the timeout."""
        url, s = server
        s.data_count = 100
        stream = await _async(url).stream("/", Empty, Empty)
        time.sleep(_TIMEOUT * 3)
        for _ in range(100):
            async with asyncio.timeout(1):
                await stream.receive()
        await stream.close_send()

    async def test_stall_while_paused(self, server: tuple[URL, _Server]) -> None:
        """Should fail the first read when the link stalled while the loop blocked.
        Ageing the late keep-alives by their receipt would return the queued data."""
        url, s = server
        s.data_count = 100
        stream = await _async(url).stream("/", Empty, Empty)
        await asyncio.sleep(_TIMEOUT)
        s.live.clear()
        await asyncio.sleep(_TIMEOUT * 2)
        with pytest.raises(Unreachable, match="no keep-alive"):
            await stream.receive()

    async def test_close_while_paused(self, server: tuple[URL, _Server]) -> None:
        """Should return the held messages, then the close, when the server closes
        the stream while the loop blocks."""
        url, s = server
        s.data_count = 20
        s.closes = True
        stream = await _async(url).stream("/", Empty, Empty)
        time.sleep(_TIMEOUT * 2)
        for _ in range(20):
            async with asyncio.timeout(1):
                await stream.receive()
        with pytest.raises(EOF):
            async with asyncio.timeout(1):
                await stream.receive()

    async def test_keep_alive_between_parts(self, server: tuple[URL, _Server]) -> None:
        """Should join a message whose parts have keep-alives between them."""
        url, s = server
        s.sends_parts = True
        stream = await _async(url).stream("/", Empty, Empty)
        async with asyncio.timeout(1):
            assert await stream.receive() == Empty()
        await stream.close_send()

    async def test_with_codec(self, server: tuple[URL, _Server]) -> None:
        """Should keep the keep-alive in a client with another codec."""
        url, s = server
        stream = await _async(url).with_codec(JSONCodec()).stream("/", Empty, Empty)
        assert s.keep_alive_query == "freighterctxkeep_alive=50000000"
        await stream.close_send()

    async def test_ping_timeout_dropped(
        self, server: tuple[URL, _Server], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should ignore the ping timeout when the server sends keep-alives, also for
        a ping sent before the client reads the open ack."""
        url, s = server
        _withhold_pongs(monkeypatch, s)
        _hold_async_open_until_ping(monkeypatch)
        client = _async(url, ping_interval=0.05, ping_timeout=0.5)
        stream = await client.stream("/", Empty, Empty)
        with pytest.raises(TimeoutError):
            async with asyncio.timeout(_TIMEOUT):
                await stream.receive()
        await stream.close_send()

    async def test_canceled_while_overdue(self, server: tuple[URL, _Server]) -> None:
        """Should keep the grace period across reads that the caller cancels, and
        still fail within it."""
        url, s = server
        stream = await _async(url).stream("/", Empty, Empty)
        s.live.clear()
        await asyncio.sleep(_TIMEOUT + 0.1)
        polls = 0
        with pytest.raises(Unreachable):
            while True:
                with pytest.raises(TimeoutError):
                    async with asyncio.timeout(_POLL):
                        await stream.receive()
                polls += 1
        # Each poll spends at least its timeout of the grace, which holds across reads.
        assert 1 < polls <= round(STALL_GRACE / _POLL)

    async def test_timeout(self, server: tuple[URL, _Server]) -> None:
        """Should time out a healthy stream past the keep-alive deadline."""
        url, _ = server
        stream = await _async(url).stream("/", Empty, Empty)
        with pytest.raises(TimeoutError):
            await stream.receive(timeout=_TIMEOUT * 3)
        await stream.close_send()

    async def test_timeout_while_overdue(self, server: tuple[URL, _Server]) -> None:
        """Should keep the caller's timeout on an overdue stream, and still fail it
        within the grace period."""
        url, s = server
        stream = await _async(url).stream("/", Empty, Empty)
        s.live.clear()
        await asyncio.sleep(_TIMEOUT + 0.1)
        polls = 0
        with pytest.raises(Unreachable):
            while True:
                with pytest.raises(TimeoutError):
                    await stream.receive(timeout=_POLL)
                polls += 1
        # Each poll spends at least its timeout of the grace, which holds across reads.
        assert 1 < polls <= round(STALL_GRACE / _POLL)

    async def test_timeout_keeps_held(self, server: tuple[URL, _Server]) -> None:
        """Should return the messages that a timed-out receive held once the link shows
        it is live."""
        url, s = server
        s.data_count = 10
        stream = await _async(url).stream("/", Empty, Empty)
        s.live.clear()
        await asyncio.sleep(_TIMEOUT + 0.1)
        with pytest.raises(TimeoutError):
            await stream.receive(timeout=_POLL)
        s.live.set()
        for _ in range(10):
            assert await stream.receive(timeout=1) == Empty()
        await stream.close_send()

    async def test_caller_timeout(self, server: tuple[URL, _Server]) -> None:
        """Should leave a healthy stream readable after a caller timeout."""
        url, _ = server
        stream = await _async(url).stream("/", Empty, Empty)
        with pytest.raises(TimeoutError):
            async with asyncio.timeout(_TIMEOUT * 3):
                await stream.receive()
        await stream.close_send()
