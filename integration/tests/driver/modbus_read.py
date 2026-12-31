#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import override

from examples.modbus import ModbusSim
from examples.modbus.server import STRING_START

import synnax as sy
from framework.utils import create_channel
from synnax import scale
from tests.driver.modbus_task import ModbusReadTaskCase
from tests.driver.task import (
    ConnectionEditCase,
    assert_streamed_values,
    delete_scales,
)


def _register_channels(
    client: sy.Synnax,
    cls: type[sy.modbus.InputRegisterReadChannel]
    | type[sy.modbus.HoldingRegisterReadChannel],
    name: str,
) -> list[sy.modbus.ReadChannel]:
    """Returns channels that read the uint8 registers at addresses 0 and 1 into the
    channels <name>_0 and <name>_1."""
    return [
        cls(
            channel=create_channel(
                client, name=f"{name}_{i}", data_type=sy.DataType.UINT8
            ).key,
            address=i,
            data_type=sy.DataType.UINT8,
        )
        for i in range(2)
    ]


def _bit_channels(
    client: sy.Synnax,
    cls: type[sy.modbus.DiscreteInputReadChannel] | type[sy.modbus.CoilReadChannel],
    name: str,
) -> list[sy.modbus.ReadChannel]:
    """Returns channels that read the bits at addresses 0 and 1 into the channels
    <name>_0 and <name>_1."""
    return [
        cls(
            channel=create_channel(
                client, name=f"{name}_{i}", data_type=sy.DataType.UINT8
            ).key,
            address=i,
        )
        for i in range(2)
    ]


class ModbusReadInputRegister(ModbusReadTaskCase):
    task_name = "Modbus Read Input Register"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        return _register_channels(
            client, sy.modbus.InputRegisterReadChannel, "input_register"
        )


class ModbusReadHoldingRegister(
    ModbusReadTaskCase, ConnectionEditCase[sy.modbus.ReadTask]
):
    task_name = "Modbus Read Holding Register"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        return _register_channels(
            client, sy.modbus.HoldingRegisterReadChannel, "holding_register"
        )

    def set_connection(self, *, simulated: bool) -> None:
        # Nothing listens on port 1.
        port = ModbusSim.port if simulated else 1
        self.client.modbus.servers.dispatch(
            self.client.modbus.servers.retrieve(name=self.device_name).key,
            sy.modbus.server.set(
                sy.modbus.server.SetPayload(
                    path=["connection", "address", "port"], value=port
                )
            ),
        )


class ModbusReadDiscreteInput(ModbusReadTaskCase):
    task_name = "Modbus Read Discrete Input"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        return _bit_channels(
            client, sy.modbus.DiscreteInputReadChannel, "discrete_input"
        )


class ModbusReadCoil(ModbusReadTaskCase):
    task_name = "Modbus Read Coil"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        return _bit_channels(client, sy.modbus.CoilReadChannel, "coil_input")


class ModbusReadMixed(ModbusReadTaskCase):
    task_name = "Modbus Read Mixed"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        registers = _register_channels(
            client, sy.modbus.InputRegisterReadChannel, "input_register"
        )
        inputs = _bit_channels(
            client, sy.modbus.DiscreteInputReadChannel, "discrete_input"
        )
        return [*registers, *inputs]


UINT8 = sy.DataType.UINT8
UINT16 = sy.DataType.UINT16
FLOAT64 = sy.DataType.FLOAT64
HR = sy.modbus.HoldingRegisterReadChannel
IR = sy.modbus.InputRegisterReadChannel
COIL = sy.modbus.CoilReadChannel
DI = sy.modbus.DiscreteInputReadChannel
HR_BIT = sy.modbus.HoldingRegisterBitReadChannel
IR_BIT = sy.modbus.InputRegisterBitReadChannel

# The simulator's fixed values make these known. Each register entry is (name, channel
# type, address, register data type, channel data type, value).
REGISTER_VALUES: list[
    tuple[str, type[HR] | type[IR], int, sy.DataType, sy.DataType, float]
] = [
    # 100 and 299 are 200 registers apart, more than one request can read.
    ("hr_100", HR, 100, UINT16, UINT16, 100),
    ("hr_299", HR, 299, UINT16, UINT16, 299),
    ("ir_100", IR, 100, UINT16, UINT16, 100),
    ("ir_299", IR, 299, UINT16, UINT16, 299),
    ("hr_float32", HR, 300, sy.DataType.FLOAT32, sy.DataType.FLOAT32, 1.5),
    ("hr_float32_high", HR, 301, UINT16, UINT16, 0x3FC0),
    ("hr_int16", HR, 302, sy.DataType.INT16, sy.DataType.INT16, -2),
    ("hr_uint32", HR, 303, sy.DataType.UINT32, sy.DataType.UINT32, 70000),
    ("hr_uint16_as_uint8", HR, 150, UINT16, UINT8, 150),
]
# (name, channel type, address, value).
BIT_VALUES: list[tuple[str, type[COIL] | type[DI], int, float]] = [
    ("coil_111", COIL, 111, 1),
    ("coil_112", COIL, 112, 0),
    ("di_101", DI, 101, 1),
    ("di_102", DI, 102, 0),
]
# (name, channel type, address, bit, value). Register 165 holds 0b10100101.
REGISTER_BIT_VALUES: list[tuple[str, type[HR_BIT] | type[IR_BIT], int, int, float]] = [
    ("hr_165_bit_0", HR_BIT, 165, 0, 1),
    ("hr_165_bit_1", HR_BIT, 165, 1, 0),
    ("hr_256_bit_8", HR_BIT, 256, 8, 1),
    ("ir_165_bit_7", IR_BIT, 165, 7, 1),
    ("ir_165_bit_6", IR_BIT, 165, 6, 0),
]
# (name, address, register data type, channel data type, curve, value).
SCALED_VALUES: list[
    tuple[str, int, sy.DataType, sy.DataType, sy.curve.Curve, float]
] = [
    ("scaled_linear", 302, sy.DataType.INT16, FLOAT64, sy.curve.linear(0.5, 10), 9),
    # A line goes on past its two points, and a table stops at its last one.
    ("scaled_map", 299, UINT16, FLOAT64, sy.curve.map((0, 200), (0, 100)), 149.5),
    ("scaled_table", 299, UINT16, FLOAT64, sy.curve.table([(0, 0), (200, 50)]), 50),
    ("scaled_polynomial", 100, UINT16, FLOAT64, sy.curve.polynomial([1, 0, 0.5]), 5001),
    # The deploy makes the channel of a scaled input a float, so an integer channel
    # keeps the fraction of 7.5 and holds 70000.
    (
        "scaled_integer",
        300,
        sy.DataType.FLOAT32,
        sy.DataType.INT16,
        sy.curve.linear(5),
        7.5,
    ),
    ("scaled_misfit", 303, sy.DataType.UINT32, UINT8, sy.curve.linear(1), 70000),
]
# The readings of scaled inputs that also save them: (name of the input, reading).
RAW_VALUES: dict[str, float] = {
    "scaled_linear": -2,
    "scaled_integer": 1.5,
}


class ModbusReadValues(ModbusReadTaskCase):
    """Reads the simulator's fixed values: a map wider than one request, each register
    data type, overlapping registers, a register cast into a narrower channel, register
    bits, registers read through each kind of scale, integer channels that the deploy
    makes floats, and the readings of two scaled registers."""

    task_name = "Modbus Read Values"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:

        def create(name: str, data_type: sy.DataType) -> int:
            return create_channel(
                client, name=f"modbus_value_{name}", data_type=data_type
            ).key

        registers: list[sy.modbus.ReadChannel] = [
            cls(channel=create(name, ch_type), address=address, data_type=reg_type)
            for name, cls, address, reg_type, ch_type, _ in REGISTER_VALUES
        ]
        bits: list[sy.modbus.ReadChannel] = [
            cls(channel=create(name, UINT8), address=address)
            for name, cls, address, _ in BIT_VALUES
        ]
        register_bits: list[sy.modbus.ReadChannel] = [
            cls(channel=create(name, UINT8), address=address, bit=bit)
            for name, cls, address, bit, _ in REGISTER_BIT_VALUES
        ]
        scaled: list[sy.modbus.ReadChannel] = [
            HR(
                channel=create(name, ch_type),
                address=address,
                data_type=reg_type,
                scale=client.scales.create(
                    name=f"modbus_value_{name}", curve=curve, rename_if_taken=True
                ).key,
                raw=sy.scale.RawReadings(channel=create(f"{name}_raw", FLOAT64))
                if name in RAW_VALUES
                else None,
            )
            for name, address, reg_type, ch_type, curve, _ in SCALED_VALUES
        ]
        return registers + bits + register_bits + scaled

    @override
    def _channel_keys(self, task: sy.modbus.ReadTask) -> list[int]:
        raws = [getattr(ch, "raw", None) for ch in task.config.channels]
        return [
            *super()._channel_keys(task),
            *(raw.channel for raw in raws if raw is not None),
        ]

    @override
    def release_channels(self) -> None:
        super().release_channels()
        assert self.tsk is not None
        delete_scales(self.client, self.tsk.config.channels)

    def run(self) -> None:
        assert self.tsk is not None
        by_name = {f"modbus_value_{v[0]}": v[-1] for v in REGISTER_VALUES}
        by_name.update({f"modbus_value_{v[0]}": v[-1] for v in BIT_VALUES})
        by_name.update({f"modbus_value_{v[0]}": v[-1] for v in REGISTER_BIT_VALUES})
        by_name.update({f"modbus_value_{v[0]}": v[-1] for v in SCALED_VALUES})
        by_name.update({f"modbus_value_{k}_raw": v for k, v in RAW_VALUES.items()})
        channels = self.client.channels.retrieve(self._channel_keys(self.tsk))
        expected = {ch.key: by_name[ch.handle] for ch in channels}
        # A replacement could not take the name of a channel that still exists.
        scaled = {f"modbus_value_{v[0]}" for v in SCALED_VALUES}
        types = {ch.handle: ch.data_type for ch in channels if ch.handle in scaled}
        assert types == dict.fromkeys(scaled, FLOAT64), (
            f"The deploy should make each scaled channel a float64, got {types}"
        )
        with self.client.open_streamer(list(expected)) as streamer, self.tsk.run():
            assert_streamed_values(
                self.client, streamer, expected=expected, task_name=self.task_name
            )


class ModbusReadTare(ModbusReadTaskCase):
    """Tares a scaled register: the tare spares the raw reading, outlives a stop, and
    ends with a clear or a new scale."""

    task_name = "Modbus Read Tare"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        def create(name: str) -> int:
            return create_channel(client, name=name, data_type=FLOAT64).key

        # The register holds 100.
        return [
            HR(
                channel=create("modbus_tare"),
                address=100,
                data_type=UINT16,
                scale=client.scales.create(
                    name="modbus_tare", curve=sy.curve.linear(0.5), rename_if_taken=True
                ).key,
                raw=sy.scale.RawReadings(channel=create("modbus_tare_raw")),
            )
        ]

    @override
    def release_channels(self) -> None:
        super().release_channels()
        assert self.tsk is not None
        delete_scales(self.client, self.tsk.config.channels)

    def _assert_values(self, expected: dict[int, float]) -> None:
        """Checks the first samples that arrive from now on."""
        with self.client.open_streamer(list(expected)) as streamer:
            assert_streamed_values(
                self.client, streamer, expected=expected, task_name=self.task_name
            )

    def run(self) -> None:
        assert self.tsk is not None
        [channel] = self.tsk.config.channels
        assert isinstance(channel, HR)
        assert channel.raw is not None and channel.scale is not None
        value, raw = channel.channel, channel.raw.channel

        def stored() -> list[float]:
            assert self.tsk is not None
            task = self.client.tasks.retrieve(key=self.tsk.key)
            return [tare.offset for tare in task.tares]

        with self.tsk.run():
            self._assert_values({value: 50, raw: 100})
            self.tsk.tare([value])
            assert stored() == [50], f"The Core should store the tare, got {stored()}"
            self._assert_values({value: 0, raw: 100})

        # The streamer opens before the start, so it gets the first sample.
        with (
            self.client.open_streamer([value]) as streamer,
            self.tsk.run(),
        ):
            assert_streamed_values(
                self.client, streamer, expected={value: 0}, task_name=self.task_name
            )
            self.tsk.clear_tare([value])
            assert stored() == [], f"A clear should remove the tare, got {stored()}"
            self._assert_values({value: 50})
            self.tsk.tare([value])

        curve = sy.curve.linear(2).model_dump()
        self.client.scales.dispatch(
            channel.scale, scale.set(scale.SetPayload(path=["curve"], value=curve))
        )
        with self.tsk.run():
            self._assert_values({value: 200})
            assert stored() == [], f"A new curve should end the tare, got {stored()}"


# (name, string length, bytes swapped, value), all from STRING_START.
STRING_VALUES: list[tuple[str, int, bool, str]] = [
    # The NUL ends the string before its length.
    ("string_nul", 8, False, "SYNNAX"),
    ("string_odd", 5, False, "SYNNA"),
    ("string_swapped", 6, True, "YSNNXA"),
]


class ModbusReadString(ModbusReadTaskCase):
    """Reads strings from holding registers."""

    task_name = "Modbus Read String"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.modbus.ReadChannel]:
        return [
            sy.modbus.HoldingRegisterStringReadChannel(
                channel=create_channel(
                    client,
                    name=f"modbus_{name}",
                    data_type=sy.DataType.STRING,
                ).key,
                address=STRING_START,
                length=length,
                bytes_swapped=swapped,
            )
            for name, length, swapped, _ in STRING_VALUES
        ]

    def run(self) -> None:
        assert self.tsk is not None
        by_name = {f"modbus_{v[0]}": v[-1] for v in STRING_VALUES}
        channels = self.client.channels.retrieve(self._channel_keys(self.tsk))
        expected = {ch.key: by_name[ch.handle] for ch in channels}
        received: dict[int, object] = {}
        timer = sy.Timer()
        with self.client.open_streamer(list(expected)) as streamer, self.tsk.run():
            while received.keys() != expected.keys():
                assert timer.elapsed() < 10 * sy.TimeSpan.SECOND, (
                    f"Strings should stream within 10s, got {received}"
                )
                frame = streamer.read(timeout=1)
                if frame is None:
                    continue
                for key in expected:
                    if key in frame and len(frame[key]) > 0:
                        received[key] = frame[key][-1]
        assert received == expected, f"Strings should be {expected}, got {received}"
