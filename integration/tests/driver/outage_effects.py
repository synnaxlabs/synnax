#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.modbus import ModbusSim

import synnax as sy
from framework import resources, wait
from framework.utils import create_time_index, hold
from tests.driver.modbus_task import assert_sim_registers, set_sim_register
from tests.driver.outage_case import (
    Fault,
    Outage,
    OutageCase,
    check_gap,
    eventually,
    gap_bound,
)

RAW = "outage_effects_raw"
CALC = "outage_effects_calc"
STAGE = "outage_effects_stage"
NAME = "outage_effects"
STATUS = "outage_effects_status"
# Holding registers above the ones that the simulator overwrites.
RAW_REGISTER = 40
STAGE_REGISTER = 41
HIGH = 100

ARC_SOURCE = f"""
import ranges
import status

inline sequence {{
    key str := ""

    stage armed {{
        {CALC} > {HIGH} => next
    }}
    stage high {{
        1 -> {STAGE}
        1 -> ranges.create(name="{NAME}") -> key
        1 -> status.set(key_or_name="{STATUS}", variant="warning", message="High")
        {CALC} < {HIGH} => next
    }}
    stage low {{
        2 -> {STAGE}
        1 -> ranges.end(key=key)
        1 -> status.set(key_or_name="{STATUS}", variant="success", message="Low")
    }}
}}
"""

# The longest normal time between two samples of the Modbus read.
SPACING = 250 * sy.TimeSpan.MILLISECOND
# The longest time the Arc takes to move to a stage after its input changes.
STAGE_TIMEOUT = 10 * sy.TimeSpan.SECOND
# Long enough for many frames of the high input, which must not start a stage again.
HIGH_TIME = 1 * sy.TimeSpan.SECOND
# The time from the last stage to the end of the outage.
PAST_STAGES = 10 * sy.TimeSpan.SECOND
WARM_UP_SAMPLES = 100
STATUS_TIMEOUT = 30 * sy.TimeSpan.SECOND
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def _running(status: sy.task.Status) -> bool:
    return status.details is not None and status.details.running


def _in_outage(what: str, at: sy.Timestamp, outage: Outage) -> None:
    if not outage.start + gap_bound(outage.fault) <= at <= outage.end:
        raise AssertionError(
            f"{what} is at {at}, not in the outage from {outage.start} to {outage.end}"
        )


class _OutageEffects(OutageCase):
    """An Arc moves through its stages during an outage on a calculated channel. It
    sets a status and creates and ends a range, which reach the Core with the times
    of the outage."""

    _sim: ModbusSim | None = None

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.simulator(ModbusSim.device_name)}

    def setup(self) -> None:
        self.set_manual_timeout(300)
        super().setup()
        self._sim = ModbusSim()
        self._sim.start()
        for name in (RAW, STAGE):
            index = create_time_index(self.core, f"{name}_time")
            self.core.channels.create(
                name=name, data_type=sy.DataType.UINT16, index=index.key
            )
        self.core.channels.create(
            name=CALC, data_type=sy.DataType.UINT16, expression=f"return {RAW} * 2"
        )

    def _set_raw(self, value: int) -> None:
        set_sim_register(RAW_REGISTER, value)

    def _stages(self) -> None:
        self._set_raw(HIGH)
        assert_sim_registers(STAGE_REGISTER, [1], timeout=STAGE_TIMEOUT)
        hold(HIGH_TIME, reason="many frames of the high input")
        self._set_raw(0)
        assert_sim_registers(STAGE_REGISTER, [2], timeout=STAGE_TIMEOUT)

    def run(self) -> None:
        device = self.core.modbus.servers.create(
            ModbusSim.create_server(self.core, self.rack.key)
        )
        read = self.core.tasks.configure(
            sy.modbus.ReadTask(
                name="outage_effects_read",
                device=device.key,
                sample_rate=100 * sy.Rate.HZ,
                stream_rate=25 * sy.Rate.HZ,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(
                        channel=self.core.channels.retrieve(RAW).key,
                        address=RAW_REGISTER,
                        data_type=sy.DataType.UINT16,
                    )
                ],
            )
        )
        write = self.core.tasks.configure(
            sy.modbus.WriteTask(
                name="outage_effects_write",
                device=device.key,
                channels=[
                    sy.modbus.HoldingRegisterWriteChannel(
                        channel=self.core.channels.retrieve(STAGE).key,
                        address=STAGE_REGISTER,
                        data_type=sy.DataType.UINT16,
                    )
                ],
            )
        )
        arc = self.core.arcs.create(
            name=NAME, text=sy.Text(raw=ARC_SOURCE), mode="text"
        )
        arc_task = self.core.arcs.update_task(arc.key, rack=self.rack.key)
        assert arc_task is not None
        start = sy.Timestamp.now()
        read.start()
        write.start()
        arc_task.execute_command("start")
        wait.task(
            self.core, arc_task.key, _running, since=start, timeout=STATUS_TIMEOUT
        )
        wait.samples(
            self.core, RAW, WARM_UP_SAMPLES, since=start, timeout=STATUS_TIMEOUT
        )

        outage = self.outage(
            gap_bound(self.fault) + 2 * STAGE_TIMEOUT + HIGH_TIME + PAST_STAGES,
            during=self._stages,
        )
        wait.samples(self.core, RAW, 1, since=outage.end, timeout=STATUS_TIMEOUT)
        window = sy.TimeRange(start, sy.Timestamp.now())

        def check() -> None:
            frame = self.core.read(window, [f"{RAW}_time", RAW])
            check_gap(
                RAW, frame[f"{RAW}_time"].to_numpy(), outage=outage, spacing=SPACING
            )
            frame = self.core.read(window, [f"{STAGE}_time", STAGE])
            stages = frame[STAGE].to_numpy().tolist()
            times = [sy.Timestamp(int(t)) for t in frame[f"{STAGE}_time"].to_numpy()]
            if stages != [1, 2]:
                stamps = ", ".join(str(t) for t in times)
                raise AssertionError(f"{STAGE} is {stages}, not [1, 2], at {stamps}")
            for at in times:
                _in_outage(f"A stage of {STAGE}", at, outage)
            ranges = self.core.ranges.retrieve(names=[NAME])
            if len(ranges) != 1:
                raise AssertionError(f"{len(ranges)} ranges are named {NAME}, not 1")
            span = ranges[0].time_range
            _in_outage("The start of the range", span.start, outage)
            _in_outage("The end of the range", span.end, outage)
            statuses = [
                s
                for s in self.core.statuses.retrieve(search_term=STATUS)
                if s.name == STATUS
            ]
            if len(statuses) != 1 or statuses[0].message != "Low":
                raise AssertionError(f"The statuses named {STATUS} are {statuses}")
            _in_outage("The status", statuses[0].time, outage)

        eventually(check, DRAIN_TIMEOUT)

    def teardown(self) -> None:
        try:
            if self._sim is not None:
                with self._try_to("stop the Modbus simulator"):
                    self._sim.stop()
        finally:
            super().teardown()


class OutageEffectsRestart(_OutageEffects):
    fault = Fault.RESTART


class OutageEffectsKill(_OutageEffects):
    fault = Fault.KILL


class OutageEffectsStall(_OutageEffects):
    fault = Fault.STALL
