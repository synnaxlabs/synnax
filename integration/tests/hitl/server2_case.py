#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The Linux Driver, run on synnax-server-2 of the HITL station: a tower with a
real-time kernel and an Arduino Mega on USB."""

import pathlib
from uuid import uuid4

import synnax as sy
from framework import resources
from synnax import serial
from tests.driver.task import create_channel, create_index
from tests.hitl.linux_case import LinuxCase

ARDUINO_PORT = (
    "/dev/serial/by-id/usb-Arduino__www.arduino.cc__0042_7583435313135101A0A1-if00"
)
"""The Arduino Mega, which runs `arduino_counter/arduino_counter.ino`: it sends the line
"<count>,<millis>" every 10 ms."""
COUNT_CHANNEL = "hitl_server2_count"
"""The channel that the count of each line of the Arduino goes to."""


class Server2Case(LinuxCase):
    """Runs the Linux Driver on server-2 for the length of a test. Server-2 dials the
    Core over the office network."""

    host = "synnax@10.1.10.210"
    ssh_key = pathlib.Path("C:/hitl/keys/server2")
    rack_name = "synnax-server-2"
    # Serial ships dark, so a Driver runs it only when a flag names it.
    start_args = "--enable-integrations arc,serial"

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.SERVER_2}

    def create_arduino_read(self, name: str, *, auto_start: bool) -> serial.ReadTask:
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
            auto_start=auto_start,
            entries=[
                sy.icd.ReadEntry(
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

    def wait_for_counts(self, *, timeout: sy.TimeSpan) -> int:
        """Returns the number of counts that arrive before 20 do or timeout passes.

        :raises AssertionError: If no count arrives.
        """
        got = 0
        timer = sy.Timer()
        with self.client.open_streamer(COUNT_CHANNEL) as streamer:
            while got < 20 and timer.elapsed() < timeout:
                frame = streamer.read(timeout=1)
                if frame is not None and COUNT_CHANNEL in frame:
                    got += len(frame[COUNT_CHANNEL])
        if got == 0:
            raise AssertionError(f"No count from the Arduino in {timeout}")
        return got
