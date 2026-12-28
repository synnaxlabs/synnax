#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""NI write task integration tests."""

from typing import TypedDict, override

import synnax as sy
from framework.utils import create_channel
from tests.driver.ni_task import NIAnalogWriteTaskCase, NIDigitalWriteTaskCase
from tests.driver.task import delete_scales
from x import spatial
from x.telem import to_float


def _do_channels(
    client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
) -> list[sy.ni.DOChannel]:
    """Create two digital output channels on port 0, lines 0 and 1."""
    return [
        sy.ni.DOChannel(
            device=devices["SYMod1"].key,
            cmd_channel=create_channel(
                client,
                name=f"ni_do_cmd_{i}",
                data_type=sy.DataType.UINT8,
            ).key,
            state_channel=create_channel(
                client,
                name=f"ni_do_state_{i}",
                data_type=sy.DataType.UINT8,
            ).key,
            port=0,
            line=i,
        )
        for i in range(2)
    ]


class NIDigitalWrite(NIDigitalWriteTaskCase):
    """Write valid digital output (0/1) on NI device port 0, lines 0 and 1."""

    task_name = "NI Digital Write"
    device_locations = ["SYMod1"]
    command_values: list[list[float]] | None = [[1, 0], [0, 1]]

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.DOChannel]:
        return _do_channels(client, devices)


class NIDigitalWriteNonzero(NIDigitalWriteTaskCase):
    """Write 42 to a digital output and verify the line turns on and its state reports
    1, with no warning from the Driver."""

    task_name = "NI Digital Write Nonzero"
    device_locations = ["SYMod1"]
    command_values: list[list[float]] | None = [[42, 0], [0, 42]]
    state_values: list[list[float]] | None = [[1, 0], [0, 1]]

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.DOChannel]:
        return _do_channels(client, devices)


class _AOPair(TypedDict):
    cmd_channel: int
    state_channel: int


def _ao_pair(
    client: sy.Synnax,
    prefix: str,
    port: int,
) -> _AOPair:
    """Create the float64 channels <prefix>_cmd_<port> and <prefix>_state_<port> of an
    analog output, and return them as the cmd_channel and state_channel arguments."""
    return _AOPair(
        cmd_channel=create_channel(
            client,
            name=f"{prefix}_cmd_{port}",
            data_type=sy.DataType.FLOAT64,
        ).key,
        state_channel=create_channel(
            client,
            name=f"{prefix}_state_{port}",
            data_type=sy.DataType.FLOAT64,
        ).key,
    )


def _ao_voltage_channels(
    client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
) -> list[sy.ni.AOVoltageChannel]:
    """Create three voltage output channels on E102Mod4 (NI 9263).

    Port 0: Map scale (-10V..+10V → 0%..100%) — user writes percent
    Port 1: No scale — user writes volts (-10 to +10)
    Port 2: Linear scale (slope=5 %/V, offset=50) — user writes percent
    """
    volts = spatial.ClosedBounds(lower=-10, upper=10)
    map_scale = client.scales.create(
        name="ni_ao_volt_map",
        input_unit="V",
        output_unit="pct",
        curve=sy.curve.map((-10, 10), (0, 100)),
        rename_if_taken=True,
    )
    # each volt = 5%, 0V = 50%
    lin_scale = client.scales.create(
        name="ni_ao_volt_lin",
        input_unit="V",
        output_unit="pct",
        curve=sy.curve.linear(5, 50),
        rename_if_taken=True,
    )
    map_scaled = sy.ni.AOVoltageChannel(
        device=devices["E102Mod4"].key,
        **_ao_pair(client, "ni_ao_volt", 0),
        port=0,
        range=volts,
        scale=map_scale.key,
    )
    nominal = sy.ni.AOVoltageChannel(
        device=devices["E102Mod4"].key,
        **_ao_pair(client, "ni_ao_volt", 1),
        port=1,
        range=volts,
    )
    lin_scaled = sy.ni.AOVoltageChannel(
        device=devices["E102Mod4"].key,
        **_ao_pair(client, "ni_ao_volt", 2),
        port=2,
        range=volts,
        scale=lin_scale.key,
    )
    return [map_scaled, nominal, lin_scaled]


def _ao_current_channels(
    client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
) -> list[sy.ni.AOCurrentChannel]:
    """Create three current output channels on E102Mod5 (NI 9265).

    Port 0: Map scale (4mA..20mA → 0%..100%) — user writes percent
    Port 1: No scale — user writes amps (0.004 to 0.020)
    Port 2: Linear scale (slope=6250 %/A, offset=-25) — user writes percent
    """
    amps = spatial.ClosedBounds(lower=0.004, upper=0.020)
    map_scale = client.scales.create(
        name="ni_ao_curr_map",
        input_unit="A",
        output_unit="pct",
        curve=sy.curve.map((0.004, 0.020), (0, 100)),
        rename_if_taken=True,
    )
    # each amp = 6250%, 0.004A = 0%
    lin_scale = client.scales.create(
        name="ni_ao_curr_lin",
        input_unit="A",
        output_unit="pct",
        curve=sy.curve.linear(6250, -25),
        rename_if_taken=True,
    )
    map_scaled = sy.ni.AOCurrentChannel(
        device=devices["E102Mod5"].key,
        **_ao_pair(client, "ni_ao_curr", 0),
        port=0,
        range=amps,
        scale=map_scale.key,
    )
    nominal = sy.ni.AOCurrentChannel(
        device=devices["E102Mod5"].key,
        **_ao_pair(client, "ni_ao_curr", 1),
        port=1,
        range=amps,
    )
    lin_scaled = sy.ni.AOCurrentChannel(
        device=devices["E102Mod5"].key,
        **_ao_pair(client, "ni_ao_curr", 2),
        port=2,
        range=amps,
        scale=lin_scale.key,
    )
    return [map_scaled, nominal, lin_scaled]


class _NIAnalogWriteBase(NIAnalogWriteTaskCase):
    """Deletes the scales of the task with its channels."""

    @override
    def release_channels(self) -> None:
        super().release_channels()
        assert self.tsk is not None
        delete_scales(self.client, self.tsk.config.channels)


class _NIAnalogWriteVoltageBase(_NIAnalogWriteBase):
    """Shared channel setup for voltage output tests on E102Mod4 (NI 9263)."""

    device_locations = ["E102Mod4"]

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.AOVoltageChannel]:
        return _ao_voltage_channels(client, devices)


class _NIAnalogWriteCurrentBase(_NIAnalogWriteBase):
    """Shared channel setup for current output tests on E102Mod5 (NI 9265)."""

    device_locations = ["E102Mod5"]

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.AOCurrentChannel]:
        return _ao_current_channels(client, devices)


class NIAnalogWriteVoltage(_NIAnalogWriteVoltageBase):
    """Write voltage on NI 9263 (E102Mod4).

    Port 0: map scale (%) | Port 1: nominal (V) | Port 2: linear scale (%)
    """

    task_name = "NI Analog Write Voltage"
    # port 0 (map): 25%=-5V, 75%=5V | port 1: -5V, 5V | port 2 (lin): 25%=-5V, 75%=5V
    command_values: list[list[float]] | None = [[25, -5, 25], [75, 5, 75]]


class NIAnalogWriteCurrent(_NIAnalogWriteCurrentBase):
    """Write current on NI 9265 (E102Mod5).

    Port 0: map scale (%) | Port 1: nominal (A) | Port 2: linear scale (%)
    """

    task_name = "NI Analog Write Current"
    # port 0 (map): 25%=8mA, 75%=16mA | port 1: 0.008A, 0.016A | port 2 (lin): 25%, 75%
    command_values: list[list[float]] | None = [[25, 0.008, 25], [75, 0.016, 75]]


def _send_oob_and_assert_state_kept(
    client: sy.Synnax,
    tsk: sy.ni.AnalogWriteTask,
    *,
    oob_values: list[float],
    task_name: str,
    timeout: sy.TimeSpan = 10 * sy.TimeSpan.SECOND,
) -> None:
    """Send out-of-bounds values and verify the state channels keep the old values.

    The task skips a command outside the range of its channel and shows a warning.
    This helper writes OOB command values,
    then reads the state channels and asserts the state does NOT match the
    commanded OOB values.
    """
    commanded = [
        ch for ch in tsk.config.channels if not isinstance(ch, sy.ni.AOFuncGenChannel)
    ]
    cmd_keys = [ch.cmd_channel for ch in commanded]
    state_keys = [ch.state_channel for ch in commanded]

    with client.open_streamer(state_keys) as streamer:
        with client.open_writer(
            start=sy.Timestamp.now(),
            channels=cmd_keys,
            name=f"{task_name}_oob_writer",
            enable_auto_commit=True,
        ) as writer:
            writer.write(["time", *cmd_keys], [sy.Timestamp.now(), *oob_values])

            received: dict[int, float] = {}
            timer = sy.Timer()
            while len(received) < len(state_keys):
                if timer.elapsed() > timeout:
                    missing = set(state_keys) - set(received.keys())
                    raise AssertionError(
                        f"{task_name}: Timeout waiting for state values. "
                        f"Missing keys: {missing}"
                    )
                frame = streamer.read(timeout=timeout)
                if frame is None:
                    continue
                for key in state_keys:
                    if key in frame and len(frame[key]) > 0:
                        received[key] = to_float(frame[key][-1])

            for state_key, cmd_key, oob_val in zip(
                state_keys, cmd_keys, oob_values, strict=True
            ):
                state_val = received[state_key]
                if state_val == oob_val:
                    cmd_ch = client.channels.retrieve(cmd_key)
                    raise AssertionError(
                        f"{task_name}: Channel '{cmd_ch.name}' state "
                        f"matches OOB command {oob_val} — expected "
                        f"the last written value"
                    )


class _NIAnalogWriteOOBBase(_NIAnalogWriteBase):
    """Base for OOB analog write tests — sends out-of-bounds values and verifies
    that the state keeps the old values.
    """

    _oob_values: list[float]

    def run(self) -> None:
        assert self.tsk is not None
        self.log("Testing: Send OOB values and verify the state keeps old values")
        with self.tsk.run():
            _send_oob_and_assert_state_kept(
                self.client,
                self.tsk,
                oob_values=self._oob_values,
                task_name=self.task_name,
            )
        self.log("State channels correctly keep the old values")


class NIAnalogWriteVoltageOOB(_NIAnalogWriteOOBBase, _NIAnalogWriteVoltageBase):
    """Send out-of-bounds voltage and verify the state keeps the old values."""

    task_name = "NI Analog Write Voltage OOB"
    command_values: list[list[float]] | None = [[25, -5, 25], [75, 5, 75]]
    # port 0 (map): 200% OOB, port 1: 15V OOB, port 2 (lin): 200% OOB
    _oob_values = [200, 15, 101]


class NIAnalogWriteCurrentOOB(_NIAnalogWriteOOBBase, _NIAnalogWriteCurrentBase):
    """Send out-of-bounds current and verify the state keeps the old values."""

    task_name = "NI Analog Write Current OOB"
    command_values: list[list[float]] | None = [[25, 0.008, 25], [75, 0.016, 75]]
    # port 0 (map): 200% OOB, port 1: 0.025A OOB, port 2 (lin): 200% OOB
    _oob_values = [200, 0.025, 101]
