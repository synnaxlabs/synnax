#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import re
import time

import pytest

import synnax as sy
from freighter import Unreachable
from tests.proxy import Proxy

# The keep-alive timeout of the proxied clients, in seconds.
TIMEOUT = 3
# The error of a read that the client's own keep-alive timeout failed. The Freighter
# specs check when it fires against a fake clock.
NO_KEEP_ALIVE = re.escape(f"no keep-alive for {float(TIMEOUT)}s")


def _stall(proxy: Proxy) -> None:
    assert proxy.blackhole() > 0


def _await_client_close(proxy: Proxy) -> None:
    while proxy.blackholed_closed_by_client != 1:
        time.sleep(0.01)


@pytest.mark.framer
class TestStall:
    def test_writer(
        self,
        stored_channel: sy.Channel,
        proxy: Proxy,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should raise Unreachable from a writer whose link stalls."""
        w = keep_alive_client.open_writer(sy.Timestamp.now(), stored_channel.key)
        _stall(proxy)
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            w.write({"time": [sy.Timestamp.now()], stored_channel.key: [1.0]})
            w.commit()

    def test_iterator(
        self,
        stored_channel: sy.Channel,
        proxy: Proxy,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should raise Unreachable from an iterator whose link stalls."""
        i = keep_alive_client.open_iterator(sy.TimeRange.MAX, stored_channel.key)
        _stall(proxy)
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            i.seek_first()

    def test_streamer(
        self, virtual_channel: sy.Channel, proxy: Proxy, keep_alive_client: sy.Synnax
    ) -> None:
        """Should raise Unreachable from a streamer whose link stalls."""
        s = keep_alive_client.open_streamer(virtual_channel.key)
        _stall(proxy)
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            s.read()

    @pytest.mark.asyncio
    async def test_async_streamer(
        self, virtual_channel: sy.Channel, proxy: Proxy, keep_alive_client: sy.Synnax
    ) -> None:
        """Should raise Unreachable from an async streamer whose link stalls."""
        s = await keep_alive_client.open_async_streamer(virtual_channel.key)
        _stall(proxy)
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            await s.read()

    def test_stall_while_paused(
        self,
        virtual_channel: sy.Channel,
        client: sy.Synnax,
        proxy: Proxy,
        keep_alive_client: sy.Synnax,
    ) -> None:
        """Should fail the first read after a paused reader resumes on a link that
        stalled during the pause, though the keep-alives queued before the stall
        arrive late. Ageing them by their receipt would return the queued frames."""
        s = keep_alive_client.open_streamer(virtual_channel.key)
        _write(client, virtual_channel, 50)
        time.sleep(TIMEOUT / 2)
        _stall(proxy)
        time.sleep(TIMEOUT * 2)
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            s.read()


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
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            stalled_keep_alive_client.open_streamer(virtual_channel.key)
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
        with pytest.raises(Unreachable, match=NO_KEEP_ALIVE):
            await stalled_keep_alive_client.open_async_streamer(virtual_channel.key)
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
            received: list[object] = []
            while len(received) < 50:
                frame = s.read(timeout=TIMEOUT)
                assert frame is not None
                received.extend(frame[virtual_channel.key])
            assert received == [float(i) for i in range(50)]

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
        received: list[object] = []
        while len(received) < 50:
            async with asyncio.timeout(TIMEOUT):
                frame = await s.read()
            received.extend(frame[virtual_channel.key])
        assert received == [float(i) for i in range(50)]
        await s.close()

    def test_idle_streamer(
        self, virtual_channel: sy.Channel, keep_alive_client: sy.Synnax
    ) -> None:
        """Should leave an idle healthy streamer open past the timeout."""
        with keep_alive_client.open_streamer(virtual_channel.key) as s:
            assert s.read(timeout=TIMEOUT * 2) is None
