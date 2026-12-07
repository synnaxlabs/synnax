#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import time

import pytest

import synnax as sy
from freighter import Unreachable
from tests.proxy import Proxy

# The keep-alive timeout of the proxied clients, in seconds.
TIMEOUT = 3
# The longest a stalled read may take to fail: the timeout, the grace period, and slack.
FAIL_WITHIN = TIMEOUT + 1.5


def _stall(proxy: Proxy) -> float:
    assert proxy.blackhole() > 0
    return time.monotonic()


def _assert_failed_in_time(start: float) -> None:
    assert time.monotonic() - start < FAIL_WITHIN


def _await_client_close(proxy: Proxy) -> None:
    deadline = time.monotonic() + FAIL_WITHIN
    while proxy.blackholed_closed_by_client != 1:
        assert time.monotonic() < deadline, "the client kept its socket open"
        time.sleep(0.01)


@pytest.mark.framer
class TestStall:
    def test_writer(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        proxy: Proxy,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should raise Unreachable from a writer whose link stalls."""
        idx, data = indexed_pair
        w = keep_alive_client.open_writer(sy.Timestamp.now(), [idx.key, data.key])
        start = _stall(proxy)
        with pytest.raises(Unreachable, match="no keep-alive"):
            w.write({idx.key: [sy.Timestamp.now()], data.key: [1.0]})
            w.commit()
        _assert_failed_in_time(start)

    def test_iterator(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        proxy: Proxy,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should raise Unreachable from an iterator whose link stalls."""
        idx, data = indexed_pair
        i = keep_alive_client.open_iterator(sy.TimeRange.MAX, [idx.key, data.key])
        start = _stall(proxy)
        with pytest.raises(Unreachable, match="no keep-alive"):
            i.seek_first()
        _assert_failed_in_time(start)

    def test_streamer(
        self, virtual_channel: sy.Channel, proxy: Proxy, keep_alive_client: sy.Synnax
    ) -> None:
        """Should raise Unreachable from a streamer whose link stalls."""
        s = keep_alive_client.open_streamer(virtual_channel.key)
        start = _stall(proxy)
        with pytest.raises(Unreachable, match="no keep-alive"):
            s.read()
        _assert_failed_in_time(start)

    @pytest.mark.asyncio
    async def test_async_streamer(
        self, virtual_channel: sy.Channel, proxy: Proxy, keep_alive_client: sy.Synnax
    ) -> None:
        """Should raise Unreachable from an async streamer whose link stalls."""
        s = await keep_alive_client.open_async_streamer(virtual_channel.key)
        start = _stall(proxy)
        with pytest.raises(Unreachable, match="no keep-alive"):
            await s.read()
        _assert_failed_in_time(start)

    def test_stall_while_paused(
        self,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
        proxy: Proxy,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should fail soon after a paused reader resumes on a link that stalled
        during the pause, though the keep-alives queued before the stall arrive late."""
        s = keep_alive_client.open_streamer(virtual_channel.key)
        _write(client, virtual_channel, 50)
        time.sleep(TIMEOUT / 2)
        _stall(proxy)
        time.sleep(TIMEOUT * 2)
        start = time.monotonic()
        with pytest.raises(Unreachable):
            while True:
                s.read()
        assert time.monotonic() - start < TIMEOUT / 2


@pytest.mark.framer
class TestStallBeforeOpenAck:
    def test_streamer(
        self,
        virtual_channel: sy.Channel,
        stalled_proxy: Proxy,
        stalled_keep_alive_client: sy.Synnax,
    ) -> None:
        """Should raise Unreachable and close the socket when the link stalls between
        the Core's first keep-alive and its open ack."""
        start = time.monotonic()
        with pytest.raises(Unreachable, match="no keep-alive"):
            stalled_keep_alive_client.open_streamer(virtual_channel.key)
        _assert_failed_in_time(start)
        _await_client_close(stalled_proxy)

    @pytest.mark.asyncio
    async def test_async_streamer(
        self,
        virtual_channel: sy.Channel,
        stalled_proxy: Proxy,
        stalled_keep_alive_client: sy.Synnax,
    ) -> None:
        """Should raise Unreachable and close the socket when the link stalls between
        the Core's first keep-alive and its open ack."""
        start = time.monotonic()
        with pytest.raises(Unreachable, match="no keep-alive"):
            await stalled_keep_alive_client.open_async_streamer(virtual_channel.key)
        _assert_failed_in_time(start)
        _await_client_close(stalled_proxy)


@pytest.mark.framer
class TestStreamerKeepAliveArgument:
    def test_deprecated(self, virtual_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should warn the caller that a streamer's keep_alive argument is
        deprecated."""
        with pytest.warns(DeprecationWarning, match="keep_alive") as record:
            s = client.open_streamer(virtual_channel.key, keep_alive=2)
        assert record[0].filename == __file__
        s.close()

    @pytest.mark.asyncio
    async def test_async_deprecated(
        self, virtual_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should warn the caller that an async streamer's keep_alive argument is
        deprecated."""
        with pytest.warns(DeprecationWarning, match="keep_alive") as record:
            s = await client.open_async_streamer(virtual_channel.key, keep_alive=2)
        assert record[0].filename == __file__
        await s.close()


def _write(client: sy.Synnax, ch: sy.Channel, count: int) -> None:
    with client.open_writer(sy.Timestamp.now(), ch.key) as w:
        for i in range(count):
            w.write({ch.key: [float(i)]})


@pytest.mark.framer
class TestPausedReader:
    def test_streamer(
        self,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should not fail a healthy streamer whose reader pauses past the timeout."""
        with keep_alive_client.open_streamer(virtual_channel.key) as s:
            _write(client, virtual_channel, 50)
            time.sleep(TIMEOUT * 2)
            received = 0
            while received < 50:
                frame = s.read(timeout=TIMEOUT)
                assert frame is not None
                received += len(frame[virtual_channel.key])

    @pytest.mark.asyncio
    async def test_async_streamer(
        self,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should not fail a healthy async streamer whose loop blocks past the
        timeout."""
        s = await keep_alive_client.open_async_streamer(virtual_channel.key)
        _write(client, virtual_channel, 50)
        time.sleep(TIMEOUT * 2)
        received = 0
        while received < 50:
            async with asyncio.timeout(TIMEOUT):
                frame = await s.read()
            received += len(frame[virtual_channel.key])
        await s.close()

    def test_idle_streamer(
        self, virtual_channel: sy.Channel, keep_alive_client: sy.Synnax
    ) -> None:
        """Should leave an idle healthy streamer open past the timeout."""
        with keep_alive_client.open_streamer(virtual_channel.key) as s:
            assert s.read(timeout=TIMEOUT * 2) is None
