#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any

import synnax as sy
from framework.telemetry import Sample, TelemetryWriter


class _Stream:
    def __init__(self) -> None:
        self.written: list[dict[str, Sample]] = []
        self.closed = False

    def write(self, data: dict[str, Sample]) -> None:
        self.written.append(dict(data))

    def close(self) -> None:
        self.closed = True


class _Client(sy.Synnax):
    """A client whose writers record what they write."""

    def __init__(self) -> None:
        self.stream = _Stream()

    def open_writer(self, *_: Any, **__: Any) -> Any:
        return self.stream


class TestTelemetryWriter:
    def test_should_write_until_stopped_and_close(self) -> None:
        client = _Client()
        checks = iter([False, True])
        updates: list[float] = []

        def update(tlm: dict[str, Sample], now: sy.Timestamp, uptime: float) -> None:
            tlm["time"] = now
            updates.append(uptime)

        writer = TelemetryWriter(
            client=client,
            tlm={},
            channels=["time"],
            update=update,
            should_stop=lambda: next(checks),
            rate=sy.TimeSpan.MILLISECOND,
        )
        writer.start()
        assert writer.stop()
        assert client.stream.closed
        assert len(client.stream.written) == 3
        assert updates[0] == 0
