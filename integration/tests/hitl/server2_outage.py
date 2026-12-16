#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Outages of the network between the Driver on server-2 and the Core, made with
iptables on server-2. Through each outage, the Driver reads the Arduino and the T7, and
an Arc on it commands the T7.

Port | Wiring
-----|-------
DAC0 | AIN0
FIO0 | FIO1
"""

from uuid import UUID

import numpy as np

import synnax as sy
from framework import wait
from framework.utils import create_indexed_pair
from synnax import serial
from tests.driver.outage_case import Fault, Outage, check_gap, eventually, gap_bound
from tests.driver.outage_counter import (
    SPACING,
    STATUS_TIMEOUT,
    WARM_UP_SAMPLES,
    check_run,
    read_counts,
    start_counter,
)
from tests.driver.task import create_channel, create_index
from tests.hitl.labjack import retrieve_labjack
from tests.hitl.outage_case import (
    DRAIN_TIMEOUT,
    RemoteOutageCase,
    check_rate,
    read_times,
)
from tests.hitl.server2_case import Server2
from tests.hitl.server2_labjack import T7_SERIAL

ARDUINO_PORT = (
    "/dev/serial/by-id/usb-Arduino__www.arduino.cc__0042_7583435313135101A0A1-if00"
)
"""The Arduino Mega, which runs `arduino_counter/arduino_counter.ino`: it sends the line
"<count>,<millis>" every 10 ms."""
COUNT = "hitl_server2_outage_count"
"""The channel that the count of each line of the Arduino goes to."""
AIN = "hitl_server2_outage_ain0"
ARC_COUNT = "hitl_server2_outage_arc"
CMD = "hitl_server2_outage_cmd"
STATE = "hitl_server2_outage_state"

T7_RATE = 1000 * sy.Rate.HZ
T7_STREAM_RATE = 25 * sy.Rate.HZ
T7_FRAME = int(T7_RATE / T7_STREAM_RATE)
STATE_RATE = 50 * sy.Rate.HZ
# The Arc sets FIO0 to the other level every 25 counts, 250 ms, so the 50 Hz states of
# FIO0 show both levels.
ARC_BODY = f"    {CMD} = u8((count / 25) % 2)"

_COMMENT = "hitl-outage"
# The rule ends on its own after this long, so a run that dies cannot leave server-2 cut
# off from the Core.
_RULE_LIFETIME_S = 180


class _Server2Outage(Server2):
    """The Linux Driver on server-2, with the integrations of the Arduino, the T7, and
    the Arc."""

    start_args = "--enable-integrations arc,labjack,serial"


class _Server2OutageCase(RemoteOutageCase[_Server2Outage]):
    """Cuts server-2 off from the Core while the Driver reads the Arduino and AIN0 of
    the T7, and an Arc counts and commands FIO0 of the T7. Checks that the tasks run on,
    that the Core gets all their data less one gap at the start of the outage, and that
    the rack reports the outage."""

    machine = _Server2Outage
    target: str
    """The iptables target that cuts the link."""
    _arc: UUID | None = None

    def run(self) -> None:
        arduino = self._create_arduino_read()
        t7, write = self._create_t7_tasks()
        started = sy.Timestamp.now()
        for task in (arduino, t7, write):
            task.start()
        program, arc = start_counter(
            self.client, self.rack.key, ARC_COUNT, body=ARC_BODY
        )
        self._arc = program.key
        for channel in (COUNT, AIN, STATE):
            wait.samples(
                self.client,
                channel,
                WARM_UP_SAMPLES,
                since=started,
                timeout=STATUS_TIMEOUT,
            )
        # The first line of the Arduino can be cut short, so the checks start after it.
        start = sy.Timestamp.now()

        outage = self.outage(since=started)
        for channel in (COUNT, AIN, ARC_COUNT, STATE):
            wait.samples(
                self.client, channel, 1, since=outage.end, timeout=STATUS_TIMEOUT
            )
        self.check_running([t.key for t in (arduino, t7, write, arc)], outage)
        window = sy.TimeRange(start, sy.Timestamp.now())

        missing: dict[str, int] = {}

        def check() -> None:
            for channel in (COUNT, ARC_COUNT):
                times, counts = read_counts(self.client, channel, window)
                missing[channel] = check_run(channel, times, counts, outage=outage)
            missing[AIN] = check_rate(
                AIN,
                read_times(self.client, f"{AIN}_time", window),
                rate=T7_RATE,
                frame=T7_FRAME,
                outage=outage,
            )
            for channel in (CMD, STATE):
                times = read_times(self.client, f"{channel}_time", window)
                check_gap(channel, times, outage=outage, spacing=SPACING)
            self._check_commanded(outage)

        eventually(check, DRAIN_TIMEOUT)
        self.log(f"Samples missing at the outage start: {missing}")
        self.check_dropped(arduino.key, missing[COUNT])
        self.check_dropped(t7.key, missing[AIN] // T7_FRAME)
        self.check_dropped(arc.key, missing[ARC_COUNT])

    def _check_commanded(self, outage: Outage) -> None:
        """Checks that FIO0 took both levels from the Arc while the Driver could not
        reach the Core.

        :raises AssertionError: If it did not.
        """
        cut_off = sy.TimeRange(outage.start + gap_bound(outage.fault), outage.end)
        states = self.client.read(cut_off, STATE).to_numpy()
        if set(np.unique(states).tolist()) != {0, 1}:
            raise AssertionError(
                f"FIO0 read {np.unique(states).tolist()} during the outage, not both "
                "levels that the Arc commands"
            )

    def _create_arduino_read(self) -> serial.ReadTask:
        """Configures a task on the Driver's rack that reads the count of each line of
        the Arduino into COUNT. Teardown deletes the task with the rack, and deletes its
        serial port and ICD."""
        device = self.client.serial.ports.create(
            serial.port.Port(
                rack=self.rack.key,
                name="HITL Arduino",
                path=ARDUINO_PORT,
                line=serial.port.Line(),
            )
        )
        self.track_test_serial_ports([device.key])
        idx = create_index(self.client, f"{COUNT}_time")
        count = create_channel(
            self.client, name=COUNT, data_type=sy.DataType.FLOAT64, index=idx.key
        )
        field = sy.icd.DelimitedTextField(name="count", position=0)
        message = sy.icd.Message(
            name="line", payload=sy.icd.TextPayload(fields=[field])
        )
        ic = self.create_test_line_icd("HITL Arduino", message)
        tsk = serial.ReadTask(
            name="HITL Server-2 Outage Arduino",
            device=device.key,
            entries=[
                sy.bus.ReadEntry(
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=message.key,
                            bindings=[
                                sy.icd.ReadBinding(field=field.key, channel=count)
                            ],
                        )
                    ],
                )
            ],
        )
        self.client.tasks.configure(tsk)
        return tsk

    def _create_t7_tasks(self) -> tuple[sy.labjack.ReadTask, sy.labjack.WriteTask]:
        """Configures a task that reads AIN0 of the T7 into AIN, and a task that writes
        FIO0 from CMD and its state to STATE."""
        device = retrieve_labjack(self.client, T7_SERIAL).key
        read = sy.labjack.ReadTask(
            name="HITL Server-2 Outage T7 Read",
            device=device,
            sample_rate=T7_RATE,
            stream_rate=T7_STREAM_RATE,
            channels=[
                sy.labjack.AnalogReadChannel(
                    port="AIN0",
                    channel=create_indexed_pair(
                        self.client, AIN, data_type=sy.DataType.FLOAT32
                    ).key,
                    range=10.0,
                )
            ],
        )
        write = sy.labjack.WriteTask(
            name="HITL Server-2 Outage T7 Write",
            device=device,
            state_rate=STATE_RATE,
            channels=[
                sy.labjack.DigitalWriteChannel(
                    port="FIO0",
                    cmd_channel=create_indexed_pair(
                        self.client, CMD, data_type=sy.DataType.UINT8
                    ).key,
                    state_channel=create_indexed_pair(
                        self.client, STATE, data_type=sy.DataType.UINT8
                    ).key,
                )
            ],
        )
        self.client.tasks.configure(read)
        self.client.tasks.configure(write)
        return read, write

    def _rule(self) -> str:
        conn = self.synnax_connection
        return (
            f"OUTPUT -p tcp -d {conn.server_address} --dport {conn.port} "
            f"-m comment --comment {_COMMENT} -j {self.target}"
        )

    def cut(self) -> None:
        rule = self._rule()
        self.driver.ssh(
            f"sudo -n systemd-run --collect --on-active={_RULE_LIFETIME_S} "
            f"iptables -D {rule} && sudo -n iptables -I {rule}"
        )

    def join(self) -> None:
        self.driver.ssh(
            f"while sudo -n iptables -D {self._rule()} 2>/dev/null; do :; done"
        )

    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            if self._arc is not None:
                with self._try_to("delete the Arc"):
                    self.client.arcs.delete(self._arc)


class Server2OutageReset(_Server2OutageCase):
    """Resets each connection of server-2 to the Core and refuses new ones, as a lost
    link does once TCP gives up. The Core keeps its side open until it finds the
    loss."""

    fault = Fault.RESET
    target = "REJECT --reject-with tcp-reset"


class Server2OutageDrop(_Server2OutageCase):
    """Drops each packet from server-2 to the Core, as a silent network loss does."""

    fault = Fault.STALL
    target = "DROP"
