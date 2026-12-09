#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""NI tasks on the USB-6000 (Dev1) of the HITL station, run by the embedded Driver.

P0.0 connects to P0.1, and P0.2 connects to AI0.
"""

from collections.abc import Callable

import synnax as sy
from tests.driver.ni_task import (
    NIAnalogReadTaskCase,
    NIDigitalReadTaskCase,
    NIDigitalWriteTaskCase,
    retrieve_present_device,
)
from tests.driver.task import create_channel, create_index, delete_channels
from x import spatial

LOCATION = "Dev1"
"""The NI MAX alias of the real USB-6000. The alias USB-6000 is a simulated device."""
# From either start level, the input must follow at least one rise and one fall.
_LEVELS = (1, 0, 1)
_LEVEL_TIMEOUT = 5 * sy.TimeSpan.SECOND


class USB6000AnalogRead(NIAnalogReadTaskCase):
    """Reads voltage from four inputs."""

    task_name = "HITL USB-6000 Analog Read"
    device_locations = [LOCATION]
    simulated = False
    SAMPLE_RATE = 1000 * sy.Rate.HZ
    STREAM_RATE = 25 * sy.Rate.HZ

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.AIChannel]:
        idx = create_index(client, "hitl_usb6000_ai_time")
        return [
            sy.ni.AIVoltageChannel(
                device=devices[LOCATION].key,
                port=i,
                channel=create_channel(
                    client,
                    name=f"hitl_usb6000_ai_{i}",
                    data_type=sy.DataType.FLOAT32,
                    index=idx.key,
                ),
                # The USB-6000 measures only against its GND.
                terminal_config="RSE",
                range=spatial.ClosedBounds(lower=-10.0, upper=10.0),
            )
            for i in range(4)
        ]


class USB6000DigitalRead(NIDigitalReadTaskCase):
    """Reads P0.1 and P0.3."""

    task_name = "HITL USB-6000 Digital Read"
    device_locations = [LOCATION]
    simulated = False
    # Digital reads are software timed.
    SAMPLE_RATE = 100 * sy.Rate.HZ
    STREAM_RATE = 25 * sy.Rate.HZ

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.DIChannel]:
        idx = create_index(client, "hitl_usb6000_di_time")
        return [
            sy.ni.DIChannel(
                device=devices[LOCATION].key,
                port=0,
                line=line,
                channel=create_channel(
                    client,
                    name=f"hitl_usb6000_di_{line}",
                    data_type=sy.DataType.UINT8,
                    index=idx.key,
                ),
            )
            for line in (1, 3)
        ]


class USB6000DigitalWrite(NIDigitalWriteTaskCase):
    """Writes P0.0 and P0.2."""

    task_name = "HITL USB-6000 Digital Write"
    device_locations = [LOCATION]
    simulated = False
    command_values: list[list[float]] | None = [[1, 0], [0, 1]]

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.DOChannel]:
        device = devices[LOCATION]
        return [_create_output(client, device, line) for line in (0, 2)]


class USB6000DigitalLoopback(USB6000DigitalRead):
    """Drives P0.0 high, low, and high, and checks that P0.1 reads each level."""

    task_name = "HITL USB-6000 Digital Loopback"

    def run(self) -> None:
        assert self.tsk is not None
        _loop_back(
            self.client,
            self.tsk,
            self._channel_keys(self.tsk)[0],
            line=0,
            level_of=lambda mean: {0.0: 0, 1.0: 1}.get(mean),
            timeout=self.COMMAND_TIMEOUT,
        )


class USB6000AnalogLoopback(USB6000AnalogRead):
    """Drives P0.2 high, low, and high, and checks that AI0 reads each level."""

    task_name = "HITL USB-6000 Analog Loopback"

    def run(self) -> None:
        assert self.tsk is not None
        _loop_back(
            self.client,
            self.tsk,
            self._channel_keys(self.tsk)[0],
            line=2,
            # Far from the 0 V of a low line and the 3.3 V or more of a high one.
            level_of=lambda volts: 1 if volts > 2.0 else 0 if volts < 0.5 else None,
            timeout=self.COMMAND_TIMEOUT,
        )


def _create_output(
    client: sy.Synnax, device: sy.ni.device.Device, line: int
) -> sy.ni.DOChannel:
    return sy.ni.DOChannel(
        device=device.key,
        cmd_channel=create_channel(
            client,
            name=f"hitl_usb6000_do_cmd_{line}",
            data_type=sy.DataType.UINT8,
            index=create_index(client, f"hitl_usb6000_do_cmd_{line}_time").key,
        ),
        state_channel=create_channel(
            client,
            name=f"hitl_usb6000_do_state_{line}",
            data_type=sy.DataType.UINT8,
            index=create_index(client, f"hitl_usb6000_do_state_{line}_time").key,
        ),
        port=0,
        line=line,
    )


def _loop_back(
    client: sy.Synnax,
    read: sy.ni.AnalogReadTask | sy.ni.DigitalReadTask,
    input_key: int,
    *,
    line: int,
    level_of: Callable[[float], int | None],
    timeout: sy.TimeSpan,
) -> None:
    """Writes each of _LEVELS to line of port 0 while read runs, and waits until a frame
    of input_key reads the level. level_of maps the mean of a frame to a level, or to
    None between levels. timeout bounds each start and stop of the tasks.

    :raises AssertionError: If the input does not reach a level within _LEVEL_TIMEOUT.
    """
    output = _create_output(client, retrieve_present_device(client, LOCATION), line)
    write = sy.ni.DigitalWriteTask(
        name=f"HITL USB-6000 Line {line} Write",
        state_rate=10 * sy.Rate.HZ,
        channels=[output],
    )
    client.tasks.configure(write)
    cmd_index = client.channels.retrieve(output.cmd_channel).index
    try:
        with (
            read.run(timeout=timeout),
            write.run(timeout=timeout),
            client.open_streamer([input_key]) as streamer,
            client.open_writer(
                sy.Timestamp.now(),
                [output.cmd_channel, cmd_index],
                enable_auto_commit=True,
            ) as writer,
        ):
            for level in _LEVELS:
                writer.write({output.cmd_channel: level, cmd_index: sy.Timestamp.now()})
                _wait_for_level(streamer, input_key, level, level_of)
    finally:
        # The Core refuses to delete a channel that a task uses.
        client.tasks.delete(write.key)
        delete_channels(client, [output.cmd_channel, output.state_channel])


def _wait_for_level(
    streamer: sy.Streamer,
    key: int,
    level: int,
    level_of: Callable[[float], int | None],
) -> None:
    mean: float | None = None
    timer = sy.Timer()
    while timer.elapsed() < _LEVEL_TIMEOUT:
        frame = streamer.read(timeout=_LEVEL_TIMEOUT)
        if frame is None or len(frame[key]) == 0:
            continue
        mean = float(frame[key].to_numpy().mean())
        if level_of(mean) == level:
            return
    raise AssertionError(f"The input read {mean}, not level {level}")
