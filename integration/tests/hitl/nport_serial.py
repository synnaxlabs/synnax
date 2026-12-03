#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Serial tasks on port 1 of the Moxa NPort 5610-8-DT of the HITL station.

The NPort runs in Real COM mode, so port 1 is COM1 on server-1. A jumper ties pins 2
(RxD) and 3 (TxD) of the port, so the port reads each byte that it sends.
"""

import pathlib
from uuid import uuid4

import synnax as sy
from framework import resources
from synnax import serial
from tests.driver.bus_task import BusDriverCase
from tests.driver.task import create_channel, create_index

PORT = "COM1"
_SETPOINTS = [12.5, 37.25, -4.125, 1000.0625, 0.0]
"""Values that the shortest decimal text holds exactly, so each one reads back equal."""
_READBACK_TIMEOUT = 5 * sy.TimeSpan.SECOND
_QUIET_WINDOW = 1 * sy.TimeSpan.SECOND
"""How long the port must stay quiet after the last setpoint comes back."""
_TASK_TIMEOUT = 10 * sy.TimeSpan.SECOND


class NPortSerialLoopback(BusDriverCase):
    """Sends each setpoint as a line such as "SET,12.5" on COM1 through a write task,
    and checks through a read task on the same port that the line comes back with its
    value, and that nothing else comes back."""

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.NPORT}

    def driver_binary(self) -> pathlib.Path:
        return pathlib.Path.home() / "synnax-binaries" / "synnax-driver.exe"

    def run(self) -> None:
        [device] = self.create_test_devices(
            [
                sy.Device(
                    key=str(uuid4()),
                    rack=self.device_rack().key,
                    location=PORT,
                    make="serial",
                    model="serial",
                    name="HITL NPort Port 1",
                    configured=True,
                    properties=serial.Properties(port=PORT).model_dump(mode="json"),
                )
            ]
        )
        field = sy.icd.DelimitedTextField(name="setpoint", position=1)
        message = sy.icd.Message(
            name="setpoint",
            payload=sy.icd.TextPayload(prefix="SET", fields=[field]),
        )
        ic = self.client.icds.create(
            sy.icd.ICD(
                name=device.name,
                messages=[message],
                framing=sy.icd.DelimitedFraming(),
            )
        )
        self.track_test_icds([ic])
        cmd_idx = create_index(self.client, "hitl_nport_setpoint_cmd_time")
        cmd = create_channel(
            self.client,
            name="hitl_nport_setpoint_cmd",
            data_type=sy.DataType.FLOAT64,
            index=cmd_idx.key,
        )
        readback_idx = create_index(self.client, "hitl_nport_setpoint_time")
        readback = create_channel(
            self.client,
            name="hitl_nport_setpoint",
            data_type=sy.DataType.FLOAT64,
            index=readback_idx.key,
        )
        write = serial.WriteTask(
            name="HITL NPort Write",
            device=device.key,
            targets=[
                sy.icd.WriteTarget(
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=field.key, channel=cmd)
                        ],
                    ),
                )
            ],
        )
        read = serial.ReadTask(
            name="HITL NPort Read",
            device=device.key,
            entries=[
                sy.icd.ReadEntry(
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=message.key,
                            bindings=[
                                sy.icd.ReadBinding(field=field.key, channel=readback)
                            ],
                        )
                    ],
                )
            ],
        )
        # Teardown deletes the rack of the Driver, with its devices and tasks.
        self.client.tasks.configure(write)
        self.client.tasks.configure(read)
        with (
            read.run(timeout=_TASK_TIMEOUT),
            write.run(timeout=_TASK_TIMEOUT),
            self.client.open_streamer(readback) as streamer,
            self.client.open_writer(
                sy.TimeStamp.now(), [cmd, cmd_idx.key], enable_auto_commit=True
            ) as writer,
        ):
            for value in _SETPOINTS:
                self.log(f"Testing: {value} comes back through the jumper")
                timer = sy.Timer()
                writer.write({cmd: value, cmd_idx.key: sy.TimeStamp.now()})
                self._wait_for_readback(streamer, readback, value)
                self.log(f"Read {value} back in {timer.elapsed()}")
            frame = streamer.read(timeout=_QUIET_WINDOW)
            if frame is not None and readback in frame:
                got = frame[readback].to_numpy().tolist()
                self.fail(f"read {got} back on {PORT} after the last setpoint")

    def _wait_for_readback(
        self, streamer: sy.Streamer, readback: int, value: float
    ) -> None:
        """Waits for one sample of readback that equals value.

        :raises RuntimeError: If another value comes back first, or none in time.
        """
        timer = sy.Timer()
        while timer.elapsed() < _READBACK_TIMEOUT:
            frame = streamer.read(timeout=0.5)
            if frame is None or readback not in frame:
                continue
            got = frame[readback].to_numpy().tolist()
            if got != [value]:
                self.fail(f"sent {value} on {PORT}, read back {got}")
            return
        self.fail(f"sent {value} on {PORT}, read nothing back in {_READBACK_TIMEOUT}")
