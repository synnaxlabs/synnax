#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A loss of the network between the Driver on server-2 and the Core."""

from uuid import uuid4

import synnax as sy
from synnax import serial
from tests.driver.task import create_channel, create_index
from tests.hitl.server2_case import Server2Case

ARDUINO_PORT = (
    "/dev/serial/by-id/usb-Arduino__www.arduino.cc__0042_7583435313135101A0A1-if00"
)
"""The Arduino Mega, which runs `arduino_counter/arduino_counter.ino`: it sends the line
"<count>,<millis>" every 10 ms."""
COUNT_CHANNEL = "hitl_server2_count"
"""The channel that the count of each line of the Arduino goes to."""

_COMMENT = "hitl-network-drop"
# The rule ends on its own after this long, so a run that dies cannot leave server-2 cut
# off from the Core.
_RULE_LIFETIME_S = 180
_COUNTS = 20
_COUNT_TIMEOUT = 30 * sy.TimeSpan.SECOND
_RECOVERY_TIMEOUT = 1 * sy.TimeSpan.MINUTE
"""How long the task may take to stream again after the network comes back. The Core
drops the dead connection within 35 s of the cut, and the Driver waits for it at most 1
minute."""


class Server2NetworkDrop(Server2Case):
    """Cuts server-2 off from the Core until the Core marks the rack as lost, then
    restores the network. Checks that the Driver comes back on its own, keeps its rack,
    and that its running Arduino read task streams again."""

    tsk: serial.ReadTask

    def setup(self) -> None:
        super().setup()
        self.tsk = self._create_arduino_read("HITL Server-2 Network Drop")
        self.tsk.start()

    def run(self) -> None:
        self._wait_for_samples(_COUNT_TIMEOUT)
        self.log("Testing: the Core sees the Driver lost")
        self._cut()
        try:
            self.driver.wait_for_rack("warning")
        finally:
            self._restore()
        timer = sy.Timer()
        self.log("Testing: the Driver comes back with its rack")
        restored = self.driver.wait_for_rack("success")
        if restored.key != self.rack.key:
            raise AssertionError(
                f"Driver enrolled rack {restored.key} instead of {self.rack.key}"
            )
        self.log("Testing: the read task streams again")
        self._wait_for_samples(_RECOVERY_TIMEOUT)
        self.log(f"Counts again {timer.elapsed()} after restore")

    def _create_arduino_read(self, name: str) -> serial.ReadTask:
        """Configures a task on the Driver's rack that reads the count of each line of
        the Arduino into COUNT_CHANNEL. Teardown deletes the task with the rack, and
        deletes its device and ICD."""
        [device] = self.create_test_devices(
            [
                sy.Device(
                    key=str(uuid4()),
                    rack=self.rack.key,
                    location=ARDUINO_PORT,
                    make="serial",
                    model="serial",
                    name="HITL Arduino",
                    configured=True,
                    properties=serial.Properties(port=ARDUINO_PORT).model_dump(
                        mode="json"
                    ),
                )
            ]
        )
        idx = create_index(self.client, f"{COUNT_CHANNEL}_time")
        count = create_channel(
            self.client,
            name=COUNT_CHANNEL,
            data_type=sy.DataType.FLOAT64,
            index=idx.key,
        )
        field = sy.icd.DelimitedTextField(name="count", position=0)
        message = sy.icd.Message(
            name="line", payload=sy.icd.TextPayload(fields=[field])
        )
        ic = self.client.icds.create(
            sy.icd.ICD(
                name="HITL Arduino",
                messages=[message],
                framing=sy.icd.DelimitedFraming(),
            )
        )
        self.track_test_icds([ic])
        tsk = serial.ReadTask(
            name=name,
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

    def _wait_for_samples(self, timeout: sy.TimeSpan) -> None:
        """Waits until _COUNTS samples of COUNT_CHANNEL arrive.

        :raises AssertionError: If fewer arrive within timeout.
        """
        got = 0
        timer = sy.Timer()
        with self.client.open_streamer(COUNT_CHANNEL) as streamer:
            while got < _COUNTS and timer.elapsed() < timeout:
                frame = streamer.read(timeout=1)
                if frame is not None and COUNT_CHANNEL in frame:
                    got += len(frame[COUNT_CHANNEL])
        if got < _COUNTS:
            raise AssertionError(
                f"Got {got} of {_COUNTS} samples of {COUNT_CHANNEL} in {timeout}"
            )

    def teardown(self) -> None:
        with self._try_to("restore the network of server-2"):
            self._restore()
        super().teardown()

    def _rule(self) -> str:
        conn = self.synnax_connection
        # A reset ends the open connections at once, as a lost link does once TCP gives
        # up, so the Driver must connect again.
        return (
            f"OUTPUT -p tcp -d {conn.server_address} --dport {conn.port} "
            f"-m comment --comment {_COMMENT} -j REJECT --reject-with tcp-reset"
        )

    def _cut(self) -> None:
        rule = self._rule()
        self.driver.ssh(
            f"sudo -n systemd-run --collect --on-active={_RULE_LIFETIME_S} "
            f"iptables -D {rule} && sudo -n iptables -I {rule}"
        )

    def _restore(self) -> None:
        self.driver.ssh(
            f"while sudo -n iptables -D {self._rule()} 2>/dev/null; do :; done"
        )
