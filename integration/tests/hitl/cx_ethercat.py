#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""EtherCAT tasks on the Beckhoff terminals of the CX5140, run by the Linux Driver.

Position | Slave  | Terminal
---------|--------|-----------------------------------------------------------------
1        | EK1100 | The coupler. It has no process data.
2        | EL1008 | 8 digital inputs. Inputs 1 to 5 and 7 connect to the EL2008.
3        | EL2008 | 8 digital outputs. Output N connects to input N of the EL1008.
4        | EL4002 | 2 analog outputs, 0 to 10 V. Output N connects to input N of the
         |        | EL3102.
5        | EL3102 | 2 differential analog inputs, -10 to 10 V.
"""

import synnax as sy
from tests.driver.task import (
    ReadTaskCase,
    create_channel,
    create_index,
    delete_channels,
)
from tests.hitl.cx_case import CXCase
from tests.hitl.ethercat import START_TIMEOUT, slave_key, wait_for_slaves

EL1008 = 2
EL2008 = 3
EL4002 = 4
EL3102 = 5
SLAVES = {EL1008: "EL1008", EL2008: "EL2008", EL4002: "EL4002", EL3102: "EL3102"}
"""The name of each slave that a test uses, by position."""

_WIRED = (1, 2, 3, 4, 5, 7)
"""The digital channels that connect the EL2008 to the EL1008."""
_FULL_SCALE = 32767
"""The raw value of 10 V on the EL4002 and the EL3102."""
_LEVEL_TIMEOUT = 5 * sy.TimeSpan.SECOND


def _raw(volts: float) -> int:
    return round(volts / 10 * _FULL_SCALE)


class _Loopback(CXCase, ReadTaskCase[sy.ethercat.ReadTask]):
    """Writes levels to the outputs of one slave, and checks that the inputs wired to
    them read the same levels. A swap of channels in either task fails the test."""

    SAMPLE_RATE = 100 * sy.Rate.HZ
    STREAM_RATE = 25 * sy.Rate.HZ
    COMMAND_TIMEOUT = START_TIMEOUT
    kind: str
    """Names the channels of the case, such as hitl_cx_<kind>_in_1."""
    input_slave: int
    input_entries: list[tuple[str, str]]
    """The PDO name and entry name of each input."""
    output_slave: int
    output_entries: list[tuple[str, str]]
    """The PDO name and entry name of each output, in the order of the inputs they
    connect to."""
    levels: list[tuple[int, ...]]
    """The raw values to write to the outputs, in turn."""
    tolerance: float
    """How far the mean of a frame of an input can be from its level."""
    slaves: dict[int, sy.Device]

    def retrieve_device(self) -> sy.Device:
        self.slaves = wait_for_slaves(self.client, self.rack.key, SLAVES)
        return self.slaves[self.input_slave]

    def create(
        self,
        *,
        device: sy.Device,
        task_name: str,
        sample_rate: sy.Rate,
        stream_rate: sy.Rate,
    ) -> sy.ethercat.ReadTask:
        idx = create_index(self.client, f"hitl_cx_{self.kind}_in_time")
        channels: list[sy.ethercat.ReadChannel] = []
        for i, (pdo_name, name) in enumerate(self.input_entries, 1):
            entry = sy.ethercat.find_entry(device, name, pdo_name=pdo_name)
            data_type = sy.DataType(entry.data_type)
            channels.append(
                sy.ethercat.EntryReadChannel(
                    device=slave_key(self.client, device),
                    index=entry.index,
                    sub_index=entry.sub_index,
                    data_type=data_type,
                    channel=create_channel(
                        self.client,
                        name=f"hitl_cx_{self.kind}_in_{i}",
                        data_type=data_type,
                        index=idx.key,
                    ),
                )
            )
        return sy.ethercat.ReadTask(
            name=task_name,
            sample_rate=sample_rate,
            stream_rate=stream_rate,
            channels=channels,
        )

    def _channel_keys(self, task: sy.ethercat.ReadTask) -> list[int]:
        return [ch.channel for ch in task.config.channels]

    def run(self) -> None:
        assert self.tsk is not None
        inputs = self._channel_keys(self.tsk)
        write = self._create_write_task()
        self.client.tasks.configure(write)
        commands = [ch.cmd_channel for ch in write.config.channels]
        cmd_index = self.client.channels.retrieve(commands[0]).index
        try:
            with (
                self.tsk.run(timeout=self.COMMAND_TIMEOUT),
                write.run(timeout=self.COMMAND_TIMEOUT),
                self.client.open_streamer(inputs) as streamer,
                self.client.open_writer(
                    sy.TimeStamp.now(),
                    [*commands, cmd_index],
                    enable_auto_commit=True,
                ) as writer,
            ):
                for levels in self.levels:
                    self.log(f"Testing: {SLAVES[self.output_slave]} writes {levels}")
                    writer.write(
                        {
                            **dict(zip(commands, levels, strict=True)),
                            cmd_index: sy.TimeStamp.now(),
                        }
                    )
                    self._wait_for_levels(streamer, inputs, levels)
        finally:
            # The Core refuses to delete a channel that a task uses.
            self.client.tasks.delete(write.key)
            delete_channels(
                self.client,
                commands + [ch.state_channel for ch in write.config.channels],
            )

    def _create_write_task(self) -> sy.ethercat.WriteTask:
        device = self.slaves[self.output_slave]
        cmd_idx = create_index(self.client, f"hitl_cx_{self.kind}_cmd_time")
        state_idx = create_index(self.client, f"hitl_cx_{self.kind}_state_time")
        channels: list[sy.ethercat.WriteChannel] = []
        for i, (pdo_name, name) in enumerate(self.output_entries, 1):
            entry = sy.ethercat.find_entry(
                device, name, pdo_name=pdo_name, direction="output"
            )
            data_type = sy.DataType(entry.data_type)
            channels.append(
                sy.ethercat.EntryWriteChannel(
                    device=slave_key(self.client, device),
                    index=entry.index,
                    sub_index=entry.sub_index,
                    data_type=data_type,
                    cmd_channel=create_channel(
                        self.client,
                        name=f"hitl_cx_{self.kind}_cmd_{i}",
                        data_type=data_type,
                        index=cmd_idx.key,
                    ),
                    state_channel=create_channel(
                        self.client,
                        name=f"hitl_cx_{self.kind}_state_{i}",
                        data_type=data_type,
                        index=state_idx.key,
                    ),
                )
            )
        return sy.ethercat.WriteTask(
            name=f"{self.task_name} Write",
            state_rate=self.SAMPLE_RATE,
            channels=channels,
        )

    def _wait_for_levels(
        self, streamer: sy.Streamer, inputs: list[int], levels: tuple[int, ...]
    ) -> None:
        """Reads streamer until one frame of each input averages to its level. A frame
        that spans a change of level averages between the two, so it never matches."""
        means: list[float] = []
        timer = sy.Timer()
        while timer.elapsed() < _LEVEL_TIMEOUT:
            frame = streamer.read(timeout=_LEVEL_TIMEOUT)
            if frame is None or any(len(frame[k]) == 0 for k in inputs):
                continue
            means = [float(frame[k].to_numpy().mean()) for k in inputs]
            if all(
                abs(mean - level) < self.tolerance
                for mean, level in zip(means, levels, strict=True)
            ):
                return
        self.fail(
            f"{SLAVES[self.input_slave]} read {means}, not {list(levels)}, from "
            f"{SLAVES[self.output_slave]}"
        )


class CXDigitalLoopback(_Loopback):
    """Turns on each wired output of the EL2008 alone, and checks that only the input of
    the EL1008 wired to it reads on."""

    task_name = "HITL CX Digital Loopback"
    kind = "digital"
    input_slave = EL1008
    input_entries = [(f"Channel {n}", "Input") for n in _WIRED]
    output_slave = EL2008
    output_entries = [(f"Channel {n}", "Output") for n in _WIRED]
    levels = [
        tuple(int(i == on) for i in range(len(_WIRED))) for on in range(len(_WIRED))
    ]
    # Every sample of the frame must read the level.
    tolerance = 0.01


class CXAnalogLoopback(_Loopback):
    """Writes a different voltage to each output of the EL4002, and checks that the
    EL3102 reads each one within 50 mV."""

    task_name = "HITL CX Analog Loopback"
    kind = "analog"
    input_slave = EL3102
    input_entries = [(f"TxPDO-Map Channel {n}", "Value") for n in (1, 2)]
    output_slave = EL4002
    output_entries = [(f"AO RxPDO-Map Outputs Ch.{n}", "Analog output") for n in (1, 2)]
    levels = [(_raw(a), _raw(b)) for a, b in [(3.0, 7.0), (8.5, 1.5), (0.5, 5.0)]]
    tolerance = float(_raw(0.05))
