#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import math

import numpy as np
from examples.modbus import ModbusSim

import synnax as sy
from framework import wait
from framework.utils import create_virtual_channel
from tests.driver.modbus_task import assert_sim_coils
from tests.driver.outage_case import (
    LEAD,
    Fault,
    ModbusOutageCase,
    Outage,
    check_gap,
    eventually,
    gap_bound,
)
from tests.driver.task import is_running

COMMAND = "outage_coil_cmd"
STATE = "outage_coil_state"
TRIGGER = "outage_high_start"
READY = "outage_high_ready"
# Above the coils that the simulator overwrites.
COIL = 30

LOW_PERIOD = 100 * sy.TimeSpan.MILLISECOND
LOW_SOURCE = f"""
authority 100

func low() {{
    {COMMAND} = 0
}}

interval({LOW_PERIOD.milliseconds_int}ms) -> low()
"""


def _high_source(hold: sy.TimeSpan) -> str:
    return f"""
import control
import time
authority 0

1 -> {READY}
{TRIGGER} == 1 => main()

func high() {{
    {COMMAND} = 1
}}

sequence main() {{
    stage active {{
        control.set_authority(200)
        time.interval(period=100ms) -> high()
        time.wait(duration={hold.milliseconds_int}ms) => release
    }}
    stage release {{
        control.set_authority(0)
    }}
}}
"""


# The longest normal time between two samples of a channel.
SPACING = 250 * sy.TimeSpan.MILLISECOND
# The longest time the high Arc takes to drive the coil after its trigger.
TAKE_TIMEOUT = 10 * sy.TimeSpan.SECOND
# The time after the gap bound, and after the latest take, that the high Arc releases.
RELEASE_MARGIN = 5 * sy.TimeSpan.SECOND
# The time from the release to the end of the outage.
PAST_RELEASE = 10 * sy.TimeSpan.SECOND
STATUS_TIMEOUT = 30 * sy.TimeSpan.SECOND
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def check_handoff(
    channel: str, times: np.ndarray, values: np.ndarray, *, outage: Outage
) -> None:
    """Checks that values are 0, then 1 from the high Arc, then 0 again from the low
    Arc, and that the high Arc releases during the outage.

    :raises AssertionError: If the values break the rule.
    """
    changes = np.flatnonzero(np.diff(values.astype(np.int64)) != 0) + 1
    runs = [int(values[0]), *(int(values[i]) for i in changes)]
    if runs != [0, 1, 0]:
        raise AssertionError(f"{channel} goes {runs}, not [0, 1, 0]")
    released = sy.Timestamp(int(times[changes[1]]))
    if not outage.start + gap_bound(outage.fault) <= released <= outage.end:
        raise AssertionError(
            f"{channel} goes back to 0 at {released}, not during the outage from "
            f"{outage.start} to {outage.end}"
        )


class _OutageControl(ModbusOutageCase):
    """Two Arcs on one Driver write one Modbus coil at authority 200 and 100. The
    first gives up control during an outage, and the coil follows the second. The
    Core gets the commands of both in order."""

    def setup(self) -> None:
        super().setup()
        for name in (COMMAND, STATE, READY):
            self.core.channels.create(name=name, data_type=sy.DataType.UINT8)
        create_virtual_channel(self.core, TRIGGER, data_type=sy.DataType.UINT8)

    def _arc(self, name: str, source: str) -> sy.Task:
        arc = self.core.arcs.create(name=name, text=sy.Text(raw=source), mode="text")
        task = self.core.arcs.update_task(arc.key, rack=self.rack.key)
        assert task is not None
        start = sy.Timestamp.now()
        task.execute_command("start")
        wait.task(self.core, task.key, is_running, since=start, timeout=STATUS_TIMEOUT)
        return task

    def run(self) -> None:
        device = self.core.modbus.servers.create(
            ModbusSim.create_server(self.core, self.rack.key)
        )
        command = self.core.channels.retrieve(COMMAND).key
        write = self.core.tasks.configure(
            sy.modbus.WriteTask(
                name="outage_coil_write",
                device=device.key,
                channels=[sy.modbus.CoilWriteChannel(channel=command, address=COIL)],
            )
        )
        read = self.core.tasks.configure(
            sy.modbus.ReadTask(
                name="outage_coil_read",
                device=device.key,
                sample_rate=100 * sy.Rate.HZ,
                stream_rate=25 * sy.Rate.HZ,
                channels=[
                    sy.modbus.CoilReadChannel(
                        channel=self.core.channels.retrieve(STATE).key, address=COIL
                    )
                ],
            )
        )
        start = sy.Timestamp.now()
        write.start()
        read.start()
        self._arc("outage_control_low", LOW_SOURCE)
        # A killed Core loses up to the lead of data before the outage, so the low Arc
        # writes for longer than that before the take, and its first run of 0 stays.
        lead = LEAD[self.fault] + SPACING
        low_samples = 10 + math.ceil(int(lead) / int(LOW_PERIOD))
        wait.samples(
            self.core, COMMAND, low_samples, since=start, timeout=STATUS_TIMEOUT
        )

        bound = gap_bound(self.fault)
        high_start = sy.Timestamp.now()
        self._arc(
            "outage_control_high",
            _high_source(TAKE_TIMEOUT + bound + RELEASE_MARGIN),
        )
        # A running Arc can still wait for its Core writer to open. A command from that
        # time takes control late, but keeps its time, which can be before the last 0 of
        # the low Arc.
        wait.samples(self.core, READY, 1, since=high_start, timeout=STATUS_TIMEOUT)
        with self.core.open_writer(sy.Timestamp.now(), TRIGGER) as writer:
            writer.write({TRIGGER: 1})
        assert_sim_coils(COIL, [True], timeout=TAKE_TIMEOUT)

        # The high Arc releases from bound + RELEASE_MARGIN to bound + TAKE_TIMEOUT +
        # RELEASE_MARGIN after the outage starts.
        outage = self.outage(bound + TAKE_TIMEOUT + RELEASE_MARGIN + PAST_RELEASE)
        assert_sim_coils(COIL, [False])
        wait.samples(self.core, STATE, 1, since=outage.end, timeout=STATUS_TIMEOUT)
        window = sy.TimeRange(start, sy.Timestamp.now())

        def check() -> None:
            for channel in (COMMAND, STATE):
                frame = self.core.read(window, [channel])
                times = frame.time(channel).to_numpy()
                check_gap(channel, times, outage=outage, spacing=SPACING)
                check_handoff(channel, times, frame[channel].to_numpy(), outage=outage)

        eventually(check, DRAIN_TIMEOUT)


class OutageControlRestart(_OutageControl):
    fault = Fault.RESTART


class OutageControlKill(_OutageControl):
    fault = Fault.KILL


class OutageControlStall(_OutageControl):
    fault = Fault.STALL
