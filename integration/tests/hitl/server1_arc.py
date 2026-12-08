#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Arc programs on the embedded Driver of the Core that close control loops through the
USB devices of server-1.

Device   | Wiring
---------|-------------
USB-6000 | P0.0 to P0.1
T4       | DAC0 to AIN0
"""

import synnax as sy
from framework import resources
from tests.driver.ni_task import retrieve_present_device
from tests.driver.task import DriverTask, create_channel, create_index
from tests.hitl.arc_loop_case import SAMPLE_RATE, STREAM_RATE, ArcLoopCase
from tests.hitl.ethercat import START_TIMEOUT
from tests.hitl.labjack import T4_SERIAL, retrieve_labjack

_USB6000_LOCATION = "Dev1"
"""The NI MAX alias of the real USB-6000. The alias USB-6000 is a simulated device."""

USB6000_SOURCE = """
func flip() {x u8} u8 {
    return 1 - x
}
hitl_usb6000_loop_in -> flip() -> hitl_usb6000_loop_cmd
"""

# DAC0 avoids the levels of LabJackAnalogLoopback, which must see DAC0 change.
MIXED_SOURCE = """
func follow() {v f32} u8 {
    if v > 2.5 {
        return 1
    }
    return 0
}
func flip() {x u8} f64 {
    if x == 1 {
        return 1.0
    }
    return 4.0
}
hitl_mixed_loop_in -> follow() -> hitl_mixed_loop_do_cmd
hitl_mixed_loop_di -> flip() -> hitl_mixed_loop_dac_cmd
"""


class _EmbeddedArcLoop(ArcLoopCase):
    """Runs the Arc and the tasks of the loop on the embedded Driver of the Core."""

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.NI}

    def arc_rack(self) -> sy.Rack:
        return self.client.racks.retrieve_embedded_rack()

    def teardown(self) -> None:
        # The Core deletes a task before its Driver stops it, and the Core keeps the
        # channels of a running task from being deleted.
        for tsk in self._tasks:
            with self._try_to(f"stop {tsk.name}"):
                tsk.stop(timeout=START_TIMEOUT)
        super().teardown()


class USB6000ArcLoop(_EmbeddedArcLoop):
    """Sets P0.0 of the USB-6000 to the other level of P0.1, which connects to it."""

    arc_source = USB6000_SOURCE
    arc_name_prefix = "USB6000ArcLoop"
    start_cmd_channel = "hitl_usb6000_loop_start_cmd"
    input_channel = "hitl_usb6000_loop_in"
    channels = [
        "hitl_usb6000_loop_in",
        "hitl_usb6000_loop_cmd",
        "hitl_usb6000_loop_state",
    ]
    threshold = 0.5

    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        return create_usb6000_loop_tasks(self.client, self.arc_name_prefix)


class MixedArcLoop(_EmbeddedArcLoop):
    """Sets P0.0 of the USB-6000 to the level of AIN0 of the T4, and DAC0 of the T4 to
    the other level of P0.1. So AIN0 flips once each round trip through both devices."""

    arc_source = MIXED_SOURCE
    arc_name_prefix = "MixedArcLoop"
    start_cmd_channel = "hitl_mixed_loop_start_cmd"
    input_channel = "hitl_mixed_loop_in"
    channels = [
        "hitl_mixed_loop_in",
        "hitl_mixed_loop_di",
        "hitl_mixed_loop_do_cmd",
        "hitl_mixed_loop_do_state",
        "hitl_mixed_loop_dac_cmd",
        "hitl_mixed_loop_dac_state",
    ]
    threshold = 2.5
    # Twice the worst round trip of this loop on the station, which was 36 ms.
    max_round_trip = 70 * sy.TimeSpan.MILLISECOND

    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        t4 = retrieve_labjack(self.client, T4_SERIAL).key
        usb6000 = retrieve_present_device(self.client, _USB6000_LOCATION).key
        read = sy.labjack.ReadTask(
            name=f"HITL {self.arc_name_prefix} AIN0 Read",
            device=t4,
            sample_rate=SAMPLE_RATE,
            stream_rate=STREAM_RATE,
            channels=[
                sy.labjack.AnalogReadChannel(
                    port="AIN0",
                    channel=create_channel(
                        self.client,
                        name="hitl_mixed_loop_in",
                        data_type=sy.DataType.FLOAT32,
                        index=create_index(self.client, "hitl_mixed_loop_in_time").key,
                    ),
                    range=10.0,
                )
            ],
        )
        write = sy.labjack.WriteTask(
            name=f"HITL {self.arc_name_prefix} DAC0 Write",
            device=t4,
            channels=[
                sy.labjack.AnalogWriteChannel(
                    port="DAC0",
                    cmd_channel=create_channel(
                        self.client,
                        name="hitl_mixed_loop_dac_cmd",
                        data_type=sy.DataType.FLOAT64,
                        index=create_index(
                            self.client, "hitl_mixed_loop_dac_cmd_time"
                        ).key,
                    ),
                    state_channel=create_channel(
                        self.client,
                        name="hitl_mixed_loop_dac_state",
                        data_type=sy.DataType.FLOAT64,
                        index=create_index(
                            self.client, "hitl_mixed_loop_dac_state_time"
                        ).key,
                    ),
                )
            ],
        )
        return [
            read,
            write,
            _read_line_1(
                self.client, usb6000, self.arc_name_prefix, "hitl_mixed_loop_di"
            ),
            _write_line_0(
                self.client, usb6000, self.arc_name_prefix, "hitl_mixed_loop_do"
            ),
        ]


def create_usb6000_loop_tasks(
    client: sy.Synnax, prefix: str
) -> list[DriverTask[sy.task.StartConfig]]:
    """Returns a task that reads P0.1 of the USB-6000 into hitl_usb6000_loop_in, and a
    task that writes P0.0, which connects to it, from hitl_usb6000_loop_cmd. The task
    names start with prefix."""
    device = retrieve_present_device(client, _USB6000_LOCATION).key
    return [
        _read_line_1(client, device, prefix, "hitl_usb6000_loop_in"),
        _write_line_0(client, device, prefix, "hitl_usb6000_loop"),
    ]


# DAQmx refuses a task name with a period, so the task names hold no P0.0 or P0.1.
def _read_line_1(
    client: sy.Synnax, device: sy.ni.device.Key, prefix: str, name: str
) -> sy.ni.DigitalReadTask:
    """Returns a task that reads P0.1 of the USB-6000 into the channel name."""
    return sy.ni.DigitalReadTask(
        name=f"HITL {prefix} Line 1 Read",
        sample_rate=SAMPLE_RATE,
        stream_rate=STREAM_RATE,
        channels=[
            sy.ni.DIChannel(
                device=device,
                port=0,
                line=1,
                channel=create_channel(
                    client,
                    name=name,
                    data_type=sy.DataType.UINT8,
                    index=create_index(client, f"{name}_time").key,
                ),
            )
        ],
    )


def _write_line_0(
    client: sy.Synnax, device: sy.ni.device.Key, prefix: str, name: str
) -> sy.ni.DigitalWriteTask:
    """Returns a task that writes P0.0 of the USB-6000 from the channel name_cmd."""
    return sy.ni.DigitalWriteTask(
        name=f"HITL {prefix} Line 0 Write",
        channels=[
            sy.ni.DOChannel(
                device=device,
                port=0,
                line=0,
                cmd_channel=create_channel(
                    client,
                    name=f"{name}_cmd",
                    data_type=sy.DataType.UINT8,
                    index=create_index(client, f"{name}_cmd_time").key,
                ),
                state_channel=create_channel(
                    client,
                    name=f"{name}_state",
                    data_type=sy.DataType.UINT8,
                    index=create_index(client, f"{name}_state_time").key,
                ),
            )
        ],
    )
