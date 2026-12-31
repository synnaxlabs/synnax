#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A full CAN bus at 1 Mbit/s between the two adapters of the HITL station."""

import numpy as np

import synnax as sy
from synnax import can
from tests.hitl.can import TASK_TIMEOUT, StationCase

_BITRATE = 1_000_000
_RATE = 9_009 * sy.Rate.HZ
"""The most frames with 8 bytes that the bus can carry: 111 bits each, with no stuff
bits."""
_MIN_RATE = 8_000
"""The bus is full at this many frames per second, as the counter in each frame needs
some stuff bits."""
_DURATION = 60 * sy.TimeSpan.SECOND


class _FullBus(StationCase):
    """Sends as many frames as the bus can carry for _DURATION, and checks that the
    other adapter reads each one once, in order."""

    SENDER: can.bus.Backend
    READER: can.bus.Backend

    def run(self) -> None:
        values = np.arange(int(_RATE) * int(_DURATION.seconds), dtype=np.uint32)
        sender = self.create_bus(self.SENDER, _BITRATE)
        reader = self.create_bus(self.READER, _BITRATE)
        counter = self.create_counter(0x2AA)
        since = sy.Timestamp.now()
        with (
            self.create_read(counter, reader).run(timeout=TASK_TIMEOUT),
            self.create_write(counter, sender).run(timeout=TASK_TIMEOUT),
        ):
            self.send([counter], values, _RATE, chunk=int(_RATE) // 4)
            got = self.receive(counter, values, since)
            health = {bus.name: self.details(bus) for bus in (sender, reader)}
            for name, d in health.items():
                self.log(
                    f"{name}: the host lost {d.dropped} frames and the adapter lost "
                    f"{d.overruns}, with {d.error_frames} error frames"
                )
            self.check(counter, got, values, since)
        frame = self.client.read(
            sy.TimeRange(since, sy.Timestamp.MAX), [counter.received]
        )
        times = frame.time(counter.received).to_numpy()
        seconds = sy.TimeSpan(int(times[-1]) - int(times[0])).seconds
        self.metrics["frames_per_second"] = rate = (len(times) - 1) / seconds
        self.log(f"Read {len(times)} frames at {rate:.0f} frames/s")
        for name, d in health.items():
            if d.dropped + d.overruns > 0:
                self.fail(
                    f"Expected {name} to lose no frames, but the host lost {d.dropped} "
                    f"and the adapter lost {d.overruns}"
                )
        if rate < _MIN_RATE:
            self.fail(f"Expected at least {_MIN_RATE} frames/s, but read {rate:.0f}")


class CANKvaserToGsUSBFullBus(_FullBus):
    """Fills the bus from the Kvaser adapter."""

    SENDER: can.bus.Backend = "kvaser"
    READER: can.bus.Backend = "gs_usb"


class CANGsUSBToKvaserFullBus(_FullBus):
    """Fills the bus from the gs_usb adapter."""

    SENDER: can.bus.Backend = "gs_usb"
    READER: can.bus.Backend = "kvaser"
