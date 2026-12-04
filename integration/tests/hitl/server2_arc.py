#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""An Arc program on the Linux Driver of server-2 that closes a control loop through the
T7 on its USB.

Port | Wiring
-----|-------
FIO0 | FIO1
"""

import synnax as sy
from tests.driver.task import DriverTask, create_channel, create_index
from tests.hitl.arc_loop_case import ArcLoopCase
from tests.hitl.labjack import retrieve_labjack
from tests.hitl.remote_driver import RemoteDriverCase
from tests.hitl.server2_case import Server2
from tests.hitl.server2_labjack import T7_SERIAL

LOOP_SOURCE = """
func flip() {x u8} u8 {
    return 1 - x
}
hitl_t7_loop_in -> flip() -> hitl_t7_loop_cmd
"""

# A round trip of this loop takes about 24 scans of the T7: 24 ms at the 1 kHz of the
# other loops, and 5 ms at 5 kHz.
_SAMPLE_RATE = 5000 * sy.Rate.HZ
_STREAM_RATE = 500 * sy.Rate.HZ


class _Server2Arc(Server2):
    """The Linux Driver on server-2, with the Arc and LabJack integrations."""

    start_args = "--enable-integrations arc,labjack"


class T7ArcLoop(RemoteDriverCase[_Server2Arc], ArcLoopCase):
    """Sets FIO0 of the T7 to the other level of FIO1, which connects to it."""

    machine = _Server2Arc
    arc_source = LOOP_SOURCE
    arc_name_prefix = "T7ArcLoop"
    start_cmd_channel = "hitl_t7_loop_start_cmd"
    input_channel = "hitl_t7_loop_in"
    channels = ["hitl_t7_loop_in", "hitl_t7_loop_cmd", "hitl_t7_loop_state"]
    threshold = 0.5

    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        return create_loop_tasks(self.client)


def create_loop_tasks(client: sy.Synnax) -> list[DriverTask[sy.task.StartConfig]]:
    """Returns a task that reads FIO1 of the T7 into hitl_t7_loop_in, and a task that
    writes FIO0, which connects to it, from hitl_t7_loop_cmd."""
    device = retrieve_labjack(client, T7_SERIAL).key
    read = sy.labjack.ReadTask(
        name="HITL T7 Loop Read",
        device=device,
        sample_rate=_SAMPLE_RATE,
        stream_rate=_STREAM_RATE,
        channels=[
            sy.labjack.DigitalReadChannel(
                port="FIO1",
                channel=create_channel(
                    client,
                    name="hitl_t7_loop_in",
                    data_type=sy.DataType.UINT8,
                    index=create_index(client, "hitl_t7_loop_in_time").key,
                ),
            )
        ],
    )
    write = sy.labjack.WriteTask(
        name="HITL T7 Loop Write",
        device=device,
        channels=[
            sy.labjack.DigitalWriteChannel(
                port="FIO0",
                cmd_channel=create_channel(
                    client,
                    name="hitl_t7_loop_cmd",
                    data_type=sy.DataType.UINT8,
                    index=create_index(client, "hitl_t7_loop_cmd_time").key,
                ),
                state_channel=create_channel(
                    client,
                    name="hitl_t7_loop_state",
                    data_type=sy.DataType.UINT8,
                    index=create_index(client, "hitl_t7_loop_state_time").key,
                ),
            )
        ],
    )
    return [read, write]
