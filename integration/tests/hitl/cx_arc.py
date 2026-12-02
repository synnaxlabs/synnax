#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Arc programs that close a loop through the EtherCAT bus that the Driver of the CX5140
runs."""

import numpy as np

import synnax as sy
from tests.driver.task import DriverTask, create_channel, create_index
from tests.hitl.arc_loop_case import (
    DURATION,
    SAMPLE_RATE,
    STREAM_RATE,
    ArcLoopCase,
)
from tests.hitl.cx_case import CXCase
from tests.hitl.cx_ethercat import EL1008, EL2008, SLAVES
from tests.hitl.ethercat import slave_key, wait_for_slaves
from tests.hitl.server2_case import Server2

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
        return create_loop_tasks(self.client, self.rack.key)


class CXArcLoopOnCore(CXArcLoop):
    """Runs the Arc of the CX loop on the embedded Driver of the Core, so each round
    trip crosses two Drivers."""

    arc_name_prefix = "CXArcLoopOnCore"

    def arc_rack(self) -> sy.Rack:
        return self.client.racks.retrieve_embedded_rack()


class CXArcLoopOnServer2(CXArcLoop):
    """Runs the Arc of the CX loop on the Driver of server-2, so each round trip crosses
    the Drivers of two machines."""

    arc_name_prefix = "CXArcLoopOnServer2"
    _server2: Server2

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {Server2.resource}

    def setup(self) -> None:
        self._server2 = self.start_driver(Server2)
        super().setup()

    def arc_rack(self) -> sy.Rack:
        return self._server2.rack


class CXArcLoopMove(CXArcLoopOnServer2):
    """Moves the Arc of the CX loop from the Driver of server-2 to the embedded Driver
    of the Core while the loop runs, then stops the Driver of server-2. Fails when the
    loop stops for longer than max_move_gap."""

    arc_name_prefix = "CXArcLoopMove"
    # Twice max_round_trip. The worst gap on the station was 21 ms, one round trip,
    # since the Core's Driver starts its copy as server-2 releases its own.
    max_move_gap = 100 * sy.TimeSpan.MILLISECOND
    _move_start: int
    _move_end: int

    def verify_sequence_execution(self) -> None:
        flips, start, end = self.record_flips(2 * DURATION, midway=self._move)
        before = flips[flips < self._move_start]
        self.check_round_trips(
            before, start=start, end=self._move_start, name="before_move_round_trip"
        )
        # The Driver of server-2 can flip the input until it stops its Arc.
        after = flips[flips > self._move_end]
        if len(after) == 0:
            self.fail(f"{self.input_channel} did not flip after the move")
        across = flips[(flips >= before[-1]) & (flips <= after[0])]
        gap = sy.TimeSpan(int(np.diff(across).max()))
        self.metrics["move_gap_ms"] = gap.milliseconds
        if gap > self.max_move_gap:
            self.fail(
                f"The loop stopped for {gap} in the move, over {self.max_move_gap}"
            )
        self.check_round_trips(
            after, start=int(after[0]), end=end, name="after_move_round_trip"
        )

    def _move(self) -> None:
        self.log("Testing: the loop runs again after the Arc moves to the Core")
        self._move_start = int(sy.TimeStamp.now())
        tsk = self.client.arcs.update_task(
            self._arc(self.arc_name).arc_key,
            rack=self.client.racks.retrieve_embedded_rack().key,
        )
        assert tsk is not None
        self.start_arc_task(tsk)
        # A start also reaches an Arc that did not move, so only a loop that runs with
        # server-2 down shows the Core's Driver runs it.
        self._server2.stop()
        self._move_end = int(sy.TimeStamp.now())


def create_loop_tasks(
    client: sy.Synnax, rack: sy.rack.Key
) -> list[DriverTask[sy.task.StartConfig]]:
    """Returns a task that reads input 1 of the EL1008 into hitl_cx_loop_in, and a task
    that writes output 1 of the EL2008, which connects to it, from hitl_cx_loop_cmd."""
    slaves = wait_for_slaves(client, rack, SLAVES)
    entry = sy.ethercat.find_entry(slaves[EL1008], "Input", pdo_name="Channel 1")
    data_type = sy.DataType(entry.data_type)
    read = sy.ethercat.ReadTask(
        name="HITL CX Loop Read",
        sample_rate=SAMPLE_RATE,
        stream_rate=STREAM_RATE,
        channels=[
            sy.ethercat.EntryReadChannel(
                device=slave_key(client, slaves[EL1008]),
                index=entry.index,
                sub_index=entry.sub_index,
                data_type=data_type,
                channel=create_channel(
                    client,
                    name="hitl_cx_loop_in",
                    data_type=data_type,
                    index=create_index(client, "hitl_cx_loop_in_time").key,
                ),
            )
        ],
    )
    entry = sy.ethercat.find_entry(
        slaves[EL2008], "Output", pdo_name="Channel 1", direction="output"
    )
    data_type = sy.DataType(entry.data_type)
    write = sy.ethercat.WriteTask(
        name="HITL CX Loop Write",
        state_rate=50 * sy.Rate.HZ,
        channels=[
            sy.ethercat.EntryWriteChannel(
                device=slave_key(client, slaves[EL2008]),
                index=entry.index,
                sub_index=entry.sub_index,
                data_type=data_type,
                cmd_channel=create_channel(
                    client,
                    name="hitl_cx_loop_cmd",
                    data_type=data_type,
                    index=create_index(client, "hitl_cx_loop_cmd_time").key,
                ),
                state_channel=create_channel(
                    client,
                    name="hitl_cx_loop_state",
                    data_type=data_type,
                    index=create_index(client, "hitl_cx_loop_state_time").key,
                ),
            )
        ],
    )
    return [read, write]
