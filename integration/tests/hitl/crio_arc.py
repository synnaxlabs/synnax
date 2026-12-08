#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""An Arc program on the real-time C++ runtime of the cRIO's Driver. It needs no C
Series modules."""

import synnax as sy
from framework.utils import create_indexed_pair, create_virtual_channel
from tests.arc.arc import ArcCase
from tests.driver.ni_task import retrieve_present_device
from tests.driver.task import DriverTask, create_channel, create_index
from tests.hitl.arc_loop_case import SAMPLE_RATE, STREAM_RATE, ArcLoopCase
from tests.hitl.crio_case import CRIOCase
from x import spatial

DOUBLE_SOURCE = """
func double() {x f64} f64 {
    return x * 2.0
}
crio_arc_in -> double() -> crio_arc_out
"""

LOOP_SOURCE = """
func flip() {v f32} f64 {
    if v > 2.5 {
        return 0.0
    }
    return 5.0
}
hitl_crio_loop_in -> flip() -> hitl_crio_loop_cmd
"""

# Over the latency of the output and the error of NTP, and far under a broken sync.
_MAX_CLOCK_SKEW = sy.TimeSpan.SECOND


class _ArcOnCRIO(CRIOCase, ArcCase):
    """Deploys the Arc to the rack of the Driver that setup started on the cRIO."""


class CRIOArc(_ArcOnCRIO):
    """Doubles each value written to an input channel. The output stamps come from the
    cRIO's clock, so they must agree with this machine's clock."""

    arc_source = DOUBLE_SOURCE
    arc_name_prefix = "CRIOArc"
    start_cmd_channel = "crio_arc_start_cmd"
    subscribe_channels = ["crio_arc_out"]

    def setup(self) -> None:
        create_virtual_channel(
            self.client, "crio_arc_in", data_type=sy.DataType.FLOAT64
        )
        create_indexed_pair(self.client, "crio_arc_out", data_type=sy.DataType.FLOAT64)
        super().setup()

    def verify_sequence_execution(self) -> None:
        for value in [21.0, -1.5]:
            self.writer.write("crio_arc_in", value)
            self.wait_for_eq("crio_arc_out", value * 2)
        now = sy.Timestamp.now()
        stamp = sy.Timestamp(
            self.client.read_latest("crio_arc_out_time").to_numpy()[-1]
        )
        skew = sy.TimeSpan(abs(int(now) - int(stamp)))
        if skew > _MAX_CLOCK_SKEW:
            self.fail(f"The cRIO's last output is {skew} off this machine's clock")


class CRIOArcLoop(CRIOCase, ArcLoopCase):
    """Sets AO0 of the NI 9263 to 0 V when AI0 of the NI 9205, which connects to it,
    reads over 2.5 V, and to 5 V when it reads under."""

    arc_source = LOOP_SOURCE
    arc_name_prefix = "CRIOArcLoop"
    start_cmd_channel = "hitl_crio_loop_start_cmd"
    input_channel = "hitl_crio_loop_in"
    channels = ["hitl_crio_loop_in", "hitl_crio_loop_cmd", "hitl_crio_loop_state"]
    threshold = 2.5

    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        return create_loop_tasks(self.client)


class CRIOArcLoopOnCore(CRIOArcLoop):
    """Runs the Arc of the cRIO loop on the embedded Driver of the Core, so each round
    trip crosses two Drivers."""

    arc_name_prefix = "CRIOArcLoopOnCore"

    def arc_rack(self) -> sy.Rack:
        return self.client.racks.retrieve_embedded_rack()


def create_loop_tasks(
    client: sy.Synnax,
    *,
    sample_rate: sy.CrudeRate = SAMPLE_RATE,
    stream_rate: sy.CrudeRate = STREAM_RATE,
    execution_rate: sy.CrudeRate = 0,
) -> list[DriverTask[sy.task.StartConfig]]:
    """Returns a task that reads AI0 of the NI 9205 into hitl_crio_loop_in, and a task
    that writes AO0 of the NI 9263, which connects to it, from hitl_crio_loop_cmd. An
    execution_rate above 0 writes AO0 at the ticks of a clock at that rate."""
    volts = spatial.ClosedBounds(lower=-10.0, upper=10.0)
    read = sy.ni.AnalogReadTask(
        name="HITL cRIO Loop Read",
        sample_rate=sample_rate,
        stream_rate=stream_rate,
        channels=[
            sy.ni.AIVoltageChannel(
                device=retrieve_present_device(client, "Mod1").key,
                port=0,
                channel=create_channel(
                    client,
                    name="hitl_crio_loop_in",
                    data_type=sy.DataType.FLOAT32,
                    index=create_index(client, "hitl_crio_loop_in_time").key,
                ),
                terminal_config="RSE",
                range=volts,
            )
        ],
    )
    write = sy.ni.AnalogWriteTask(
        name="HITL cRIO Loop Write",
        state_rate=50 * sy.Rate.HZ,
        execution_rate=execution_rate,
        channels=[
            sy.ni.AOVoltageChannel(
                device=retrieve_present_device(client, "Mod2").key,
                port=0,
                cmd_channel=create_channel(
                    client,
                    name="hitl_crio_loop_cmd",
                    data_type=sy.DataType.FLOAT64,
                    index=create_index(client, "hitl_crio_loop_cmd_time").key,
                ),
                state_channel=create_channel(
                    client,
                    name="hitl_crio_loop_state",
                    data_type=sy.DataType.FLOAT64,
                    index=create_index(client, "hitl_crio_loop_state_time").key,
                ),
                range=volts,
            )
        ],
    )
    return [read, write]
