#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Modbus TCP tasks on the Waveshare Modbus POE ETH Relay (B) of the HITL station, run
by the embedded Driver.

The relay answers as unit 1 on port 4196. Coils 0 to 7 switch relays 1 to 8, and
discrete inputs 0 to 7 read DI1 to DI8. The normally open contact of each of relays 1 to
4 connects its DI to DGND, so relay N on reads DI N on.
"""

from typing import override

import synnax as sy
from framework import resources
from framework.hardware_case import HardwareCase
from tests.driver.task import (
    ReadTaskCase,
    create_channel,
    create_index,
    delete_channels,
)
from x import net

HOST = "10.1.10.233"
PORT = 4196
UNIT = 1

_WIRED_RELAYS = 4
"""Relays 1 to 4 connect to DI1 to DI4."""
_LEVELS = [(1, 0, 0, 0), (0, 1, 0, 0), (0, 0, 1, 0), (0, 0, 0, 1), (0, 0, 0, 0)]
_LEVEL_TIMEOUT = 5 * sy.TimeSpan.SECOND


class ModbusRelayLoopback(HardwareCase, ReadTaskCase[sy.modbus.ReadTask]):
    """Turns on each wired relay alone through a write task, and checks through a read
    task that only the input wired to it reads on. Then turns every relay off."""

    task_name = "HITL Modbus Relay Loopback"
    SAMPLE_RATE = 20 * sy.Rate.HZ
    STREAM_RATE = 10 * sy.Rate.HZ
    _commands: list[int] = []

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.MODBUS_RELAY}

    @override
    def create_task(self) -> sy.modbus.ReadTask:
        server = self.client.modbus.servers.create(
            sy.modbus.server.Server(
                name="HITL Modbus Relay",
                rack=self.client.racks.retrieve_embedded_rack().key,
                connection=sy.modbus.server.TCPConnection(
                    address=net.Address(host=HOST, port=PORT), unit_id=UNIT
                ),
            )
        )
        self.track_test_modbus_servers([server.key])
        idx = create_index(self.client, "hitl_modbus_di_time")
        return sy.modbus.ReadTask(
            name=self.task_name,
            device=server.key,
            sample_rate=self.SAMPLE_RATE,
            stream_rate=self.STREAM_RATE,
            channels=[
                sy.modbus.DiscreteInputReadChannel(
                    address=n,
                    channel=create_channel(
                        self.client,
                        name=f"hitl_modbus_di_{n + 1}",
                        data_type=sy.DataType.UINT8,
                        index=idx.key,
                    ),
                )
                for n in range(_WIRED_RELAYS)
            ],
        )

    def _channel_keys(self, task: sy.modbus.ReadTask) -> list[int]:
        return [ch.channel for ch in task.config.channels]

    @override
    def release_channels(self) -> None:
        self.delete_test_servers()

    @override
    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            with self._try_to("delete command channels"):
                delete_channels(self.client, self._commands)

    def run(self) -> None:
        assert self.tsk is not None
        inputs = self._channel_keys(self.tsk)
        cmd_idx = create_index(self.client, "hitl_modbus_relay_cmd_time")
        commands = [
            create_channel(
                self.client,
                name=f"hitl_modbus_relay_cmd_{n + 1}",
                data_type=sy.DataType.UINT8,
                index=cmd_idx.key,
            )
            for n in range(_WIRED_RELAYS)
        ]
        self._commands = commands
        write = sy.modbus.WriteTask(
            name=f"{self.task_name} Write",
            device=self.tsk.config.device,
            channels=[
                sy.modbus.CoilWriteChannel(address=n, channel=cmd)
                for n, cmd in enumerate(commands)
            ],
        )
        self.client.tasks.configure(write)
        try:
            with (
                self.tsk.run(timeout=self.COMMAND_TIMEOUT),
                write.run(timeout=self.COMMAND_TIMEOUT),
                self.client.open_streamer(inputs) as streamer,
                self.client.open_writer(
                    sy.Timestamp.now(),
                    [*commands, cmd_idx.key],
                    enable_auto_commit=True,
                ) as writer,
            ):
                try:
                    for levels in _LEVELS:
                        self.log(f"Testing: relays 1 to {_WIRED_RELAYS} at {levels}")
                        writer.write(
                            {
                                **dict(zip(commands, levels, strict=True)),
                                cmd_idx.key: sy.Timestamp.now(),
                            }
                        )
                        self._wait_for_levels(streamer, inputs, levels)
                finally:
                    # A failed level leaves a relay on until the next run.
                    writer.write(
                        {**dict.fromkeys(commands, 0), cmd_idx.key: sy.Timestamp.now()}
                    )
        finally:
            # The Core refuses to delete a Modbus server that a task uses.
            self.client.tasks.delete(write.key)

    def _wait_for_levels(
        self, streamer: sy.Streamer, inputs: list[int], levels: tuple[int, ...]
    ) -> None:
        """Reads streamer until every sample of one frame of each input reads its
        level."""
        got: list[list[int]] = []
        timer = sy.Timer()
        while timer.elapsed() < _LEVEL_TIMEOUT:
            frame = streamer.read(timeout=_LEVEL_TIMEOUT)
            if frame is None or any(len(frame[k]) == 0 for k in inputs):
                continue
            got = [frame[k].to_numpy().tolist() for k in inputs]
            if all(
                all(v == level for v in samples)
                for samples, level in zip(got, levels, strict=True)
            ):
                return
        self.fail(f"DI1 to DI{_WIRED_RELAYS} read {got}, not {list(levels)}")
