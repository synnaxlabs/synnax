#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from typing import Literal

import numpy as np
import pandas as pd
import pytest

import synnax as sy
from alamos import NOOP
from freighter import URL, HTTPStatusError
from synnax.exceptions import create_registry
from synnax.framer import Deleter, DiskSpace, DiskUsage
from synnax.transport import Transport
from tests.channel import create_stored
from x.strings import random_name
from x.telem import seconds_linspace

SECOND = sy.TimeSpan.SECOND


@pytest.mark.framer
@pytest.mark.delete
class TestDeleter:
    @pytest.mark.parametrize("by", ["key", "name"])
    def test_basic_delete(
        self,
        stored_channel: sy.Channel,
        client: sy.Synnax,
        by: Literal["key", "name"],
    ) -> None:
        """Should delete the samples in a time range from a channel named by its key or
        its name."""
        ch = stored_channel
        with client.open_writer(sy.TimeSpan.SECOND * 1, ch) as w:
            stamps = seconds_linspace(1, count=50)
            w.write(pd.DataFrame({"time": stamps, ch.key: np.arange(50.0)}))
            w.commit()

        client.delete(
            [ch.key if by == "key" else ch.name],
            sy.TimeRange(0, sy.Timestamp(25 * sy.TimeSpan.SECOND)),
        )

        series = ch.read(sy.TimeRange.MAX)
        assert series.to_numpy().tolist() == list(range(24, 50))
        assert series.time_range == sy.TimeRange(
            sy.Timestamp(25 * sy.TimeSpan.SECOND),
            sy.Timestamp(50 * sy.TimeSpan.SECOND) + sy.TimeSpan.NANOSECOND,
        )

    def test_delete_keeps_keyframe(self, client: sy.Synnax) -> None:
        """Should keep the video frames that the first frame after the range needs"""
        ch = create_stored(client, sy.DataType.VIDEO)
        frames = [
            sy.VideoSample(
                data=bytes([i]), codec=sy.VideoCodec.h264, keyframe=i % 5 == 0
            ).encode()
            for i in range(10)
        ]
        ch.write(0, frames, time=seconds_linspace(1, count=10))

        client.delete([ch.key], sy.TimeRange(0, 8 * sy.TimeSpan.SECOND))

        assert list(ch.read(sy.TimeRange.MAX)) == frames[5:]

    def test_delete_channel_not_found_key(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        ch, deleted = stored_channel, create_stored(client, sy.DataType.FLOAT64)
        ch.write(0, np.arange(50.0), time=seconds_linspace(1, count=50))
        # Delete the other channel first so we know its key is not found
        client.channels.delete([deleted])
        with pytest.raises(sy.NotFoundError):
            client.delete([ch.key, deleted.key], sy.TimeRange.MAX)

        data = ch.read(sy.TimeRange.MAX)
        assert data.size == 50 * 8

    def test_delete_with_writer(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should refuse a delete of the time that a persist only writer holds"""
        ch = stored_channel
        with client.open_writer(
            sy.Timestamp(1 * sy.TimeSpan.SECOND), ch.key, mode="persist"
        ):
            with pytest.raises(sy.UnauthorizedError):
                client.delete(
                    [ch.key],
                    sy.TimeRange(
                        sy.Timestamp(1 * sy.TimeSpan.SECOND).range(
                            sy.Timestamp(2 * sy.TimeSpan.SECOND)
                        )
                    ),
                )

    def test_delete_while_recording(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should delete all but the newest saved sample of a channel that a writer
        records, and let the writer go on"""
        ch = stored_channel

        def delete() -> list[float] | None:
            client.delete([ch.key], sy.TimeRange.MAX)
            left = ch.read(sy.TimeRange.MAX).to_numpy().tolist()
            return left if len(left) == 1 else None

        with client.open_writer(1 * sy.TimeSpan.SECOND, ch) as w:
            stamps = seconds_linspace(1, count=5)
            w.write(pd.DataFrame({"time": stamps, ch.key: np.arange(5.0)}))
            w.commit()
            assert sy.poll(delete, timeout=10, interval=0.05) == [4.0]
            stamps = seconds_linspace(6, count=1)
            w.write(pd.DataFrame({"time": stamps, ch.key: [5.0]}))
            w.commit()

        assert ch.read(sy.TimeRange.MAX).to_numpy().tolist() == [4.0, 5.0]

    def test_keep_ranges(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should keep the samples in ranges, and preview what the delete takes"""
        ch = stored_channel
        start = sy.Timestamp.now()
        ch.write(start, np.arange(10.0), time=[start + i * SECOND for i in range(10)])
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.TimeRange(start + 4 * SECOND, start + 6 * SECOND),
        )
        tr = sy.TimeRange(start, start + 8 * SECOND)

        # Ranges of other tests can hold the same time, so this names only its own.
        preview = client.preview_delete(ch, tr)
        (loss,) = (r for r in preview.ranges if r.key == rng.key)
        assert loss.name == rng.name
        assert 0 < loss.size <= preview.in_ranges <= preview.size
        assert preview.hidden_ranges == 0
        kept = client.preview_delete([ch.name], tr, keep_ranges=True)
        assert kept.ranges == []
        assert kept.in_ranges == 0
        assert kept.size < preview.size
        assert ch.read(sy.TimeRange.MAX).to_numpy().size == 10

        client.delete(ch, tr, keep_ranges=True)
        assert {4.0, 5.0, 8.0, 9.0} <= set(ch.read(sy.TimeRange.MAX).to_numpy())
        client.delete(ch, tr)
        assert ch.read(sy.TimeRange.MAX).to_numpy().tolist() == [8.0, 9.0]

    def test_keep_ranges_older_core(self) -> None:
        """Should fail, and delete nothing, on a Core that cannot keep ranges"""
        deletes = 0

        class OlderCore(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                nonlocal deletes
                self.rfile.read(int(self.headers["Content-Length"]))
                known = self.path.rstrip("/").endswith("/frame/delete")
                deletes += known
                self.send_response(200 if known else 404)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", "2")
                self.end_headers()
                self.wfile.write(b"{}")

        server = HTTPServer(("localhost", 0), OlderCore)
        threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True).start()
        try:
            unary = Transport(
                url=URL(host="localhost", port=server.server_address[1]),
                instrumentation=NOOP,
                registry=create_registry(),
                secure=False,
            ).unary
            deleter = Deleter(client=unary, instrumentation=NOOP)
            with pytest.raises(HTTPStatusError, match="404"):
                deleter.delete(1, sy.TimeRange.MAX, keep_ranges=True)
            assert deletes == 0
            deleter.delete(1, sy.TimeRange.MAX)
            assert deletes == 1
        finally:
            server.shutdown()
            server.server_close()


@pytest.mark.framer
class TestDiskUsage:
    def test_channels(self, client: sy.Synnax) -> None:
        """Should return the usage of each channel, named by its key or its name, and
        the size in each time range"""
        written, empty = (create_stored(client, sy.DataType.FLOAT64) for _ in range(2))
        written.write(0, np.arange(10.0), time=seconds_linspace(1, count=10))
        usage = client.disk_usage(
            [empty.key, written.name],
            [sy.TimeRange(0, 100 * SECOND), (200 * SECOND, 300 * SECOND)],
        )
        assert [ch.key for ch in usage.channels] == [written.key, empty.key]
        first, second = usage.channels
        assert first.size >= 80
        assert first.deleted == 0
        assert first.stored is not None
        assert first.stored.start == sy.Timestamp(1 * SECOND)
        assert second.size == 0
        assert second.stored is None
        assert usage.time_ranges == [first.size + usage.clocks.size, 0]
        assert usage.unread == []

    def test_deletable(self, client: sy.Synnax) -> None:
        """Should leave out of each time range the timestamps that another channel also
        uses"""
        one, other = (create_stored(client, sy.DataType.FLOAT64) for _ in range(2))
        client.write(
            0,
            {
                "time": seconds_linspace(1, count=10),
                one.key: np.arange(10.0),
                other.key: np.arange(10.0),
            },
        )
        full = client.disk_usage(one.key, [sy.TimeRange.MAX])
        usage = client.disk_usage(one.key, [sy.TimeRange.MAX], deletable=True)
        assert full.clocks.size > 0
        assert full.time_ranges == [full.channels[0].size + full.clocks.size]
        assert usage.time_ranges == [full.channels[0].size]

    def test_every_channel(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should return the usage of every channel by default, and of none for an
        empty list"""
        keys = [ch.key for ch in client.disk_usage().channels]
        assert stored_channel.key in keys
        none = client.disk_usage([], [sy.TimeRange.MAX])
        assert none.channels == []
        assert none.time_ranges == [0]

    def test_disk(self) -> None:
        """Should hold the space of the disk that the Core sends, and None without it"""
        usage = {
            "channels": [],
            "clocks": {"size": 0, "deleted": 0},
            "time_ranges": [],
            "unread": [],
        }
        disk = {"size": 100, "free": 40, "reserve": 5}
        read = DiskUsage.model_validate({**usage, "disk": disk}).disk
        assert read == DiskSpace(
            size=sy.Size(100), free=sy.Size(40), reserve=sy.Size(5)
        )
        assert DiskUsage.model_validate(usage).disk is None


@pytest.mark.framer
@pytest.mark.delete
class TestDeleterCrudeTimeRange:
    @pytest.mark.parametrize("form", ["tuple", "mapping"])
    def test_crude_time_range(
        self,
        stored_channel: sy.Channel,
        client: sy.Synnax,
        form: Literal["tuple", "mapping"],
    ) -> None:
        """Should delete the samples in a time range given as a tuple or a mapping"""
        ch = stored_channel
        ch.write(0, np.arange(50.0), time=seconds_linspace(1, count=50))
        start, end = sy.Timestamp(0), sy.Timestamp(25 * sy.TimeSpan.SECOND)
        tr: sy.telem.CrudeTimeRange = (
            (start, end) if form == "tuple" else {"start": start, "end": end}
        )
        Deleter(client=client._transport.unary, instrumentation=NOOP).delete(
            [ch.key], tr
        )
        series = ch.read(sy.TimeRange.MAX)
        assert series.to_numpy().size == 26
        assert series.time_range is not None
        assert series.time_range.start == sy.Timestamp(25 * sy.TimeSpan.SECOND)
