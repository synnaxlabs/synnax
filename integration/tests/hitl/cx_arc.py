#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""An Arc program on the Driver of the CX5140 that runs the EtherCAT bus."""

import synnax as sy
from tests.driver.task import DriverTask, create_channel, create_index
from tests.hitl.arc_loop_case import ArcLoopCase
from tests.hitl.cx_case import CXCase
from tests.hitl.cx_ethercat import EL1008, EL2008, SLAVES
from tests.hitl.ethercat import wait_for_slaves

LOOP_SOURCE = """
func flip() {x u8} u8 {
    return 1 - x
}
hitl_cx_loop_in -> flip() -> hitl_cx_loop_cmd
"""


class CXArcLoop(CXCase, ArcLoopCase):
    """Sets output 1 of the EL2008 to the other level of input 1 of the EL1008, which
    connects to it."""

    arc_source = LOOP_SOURCE
    arc_name_prefix = "CXArcLoop"
    start_cmd_channel = "hitl_cx_loop_start_cmd"
    input_channel = "hitl_cx_loop_in"
    channels = ["hitl_cx_loop_in", "hitl_cx_loop_cmd", "hitl_cx_loop_state"]
    threshold = 0.5

    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        slaves = wait_for_slaves(self.client, self.rack.key, SLAVES)
        entry = sy.ethercat.find_entry(slaves[EL1008], "Input", pdo_name="Channel 1")
        data_type = sy.DataType(entry.data_type)
        read = sy.ethercat.ReadTask(
            name="HITL CX Arc Loop Read",
            sample_rate=self.SAMPLE_RATE,
            stream_rate=self.STREAM_RATE,
            channels=[
                sy.ethercat.EntryReadChannel(
                    device=slaves[EL1008].key,
                    index=entry.index,
                    sub_index=entry.sub_index,
                    data_type=data_type,
                    channel=create_channel(
                        self.client,
                        name="hitl_cx_loop_in",
                        data_type=data_type,
                        index=create_index(self.client, "hitl_cx_loop_in_time").key,
                    ),
                )
            ],
        )
        entry = sy.ethercat.find_entry(
            slaves[EL2008], "Output", pdo_name="Channel 1", direction="output"
        )
        data_type = sy.DataType(entry.data_type)
        write = sy.ethercat.WriteTask(
            name="HITL CX Arc Loop Write",
            state_rate=50 * sy.Rate.HZ,
            channels=[
                sy.ethercat.EntryWriteChannel(
                    device=slaves[EL2008].key,
                    index=entry.index,
                    sub_index=entry.sub_index,
                    data_type=data_type,
                    cmd_channel=create_channel(
                        self.client,
                        name="hitl_cx_loop_cmd",
                        data_type=data_type,
                        index=create_index(self.client, "hitl_cx_loop_cmd_time").key,
                    ),
                    state_channel=create_channel(
                        self.client,
                        name="hitl_cx_loop_state",
                        data_type=data_type,
                        index=create_index(self.client, "hitl_cx_loop_state_time").key,
                    ),
                )
            ],
        )
        return [read, write]


class CXArcLoopOnCore(CXArcLoop):
    """Runs the Arc of the CX loop on the embedded Driver of the Core, so each round
    trip crosses two Drivers."""

    arc_name_prefix = "CXArcLoopOnCore"

    def arc_rack(self) -> sy.Rack:
        return self.client.racks.retrieve_embedded_rack()
