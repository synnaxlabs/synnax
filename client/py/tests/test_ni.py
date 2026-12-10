#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import math
from typing import Any
from uuid import UUID, uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from x import spatial
from x.strings import random_name


@pytest.mark.ni
class TestNITask:
    def test_parse_analog_read_task(self) -> None:
        data = {
            "sample_rate": 10,
            "stream_rate": 5,
            "auto_start": True,
            "channels": [
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "k09AWoiyLxN",
                    "type": "ai_voltage",
                    "terminal_config": "Cfg_Default",
                    "channel": 1048582,
                    "port": 0,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "Volts",
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "Ar7iVF6Tjzf",
                    "type": "ai_thermocouple",
                    "channel": 1048583,
                    "port": 1,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "DegC",
                    "thermocouple_type": "J",
                    "cjc": {"source": "builtin"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "3zRNCIt6H0A",
                    "channel": 1048584,
                    "type": "ai_rtd",
                    "port": 2,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "DegC",
                    "rtd_type": "Pt3750",
                    "resistance_config": "2Wire",
                    "current_excit_source": "Internal",
                    "current_excit_val": 0,
                    "r0": 0,
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "2dYSMHhZHtt",
                    "type": "ai_pressure_bridge_two_point_lin",
                    "channel": 1048585,
                    "port": 3,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "units": "PoundsPerSquareInch",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 0,
                    "electrical_units": "mVoltsPerVolt",
                    "physical_units": "PoundsPerSquareInch",
                    "first_electrical_val": 0,
                    "first_physical_val": 0,
                    "second_electrical_val": 1,
                    "second_physical_val": 1,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "h6aNsbt9iXo",
                    "type": "ai_accel",
                    "channel": 1048586,
                    "port": 4,
                    "units": "g",
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "sensitivity": 0,
                    "sensitivity_units": "mVoltsPerG",
                    "current_excit_source": "Internal",
                    "current_excit_val": 0,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "88xDWnrIF90",
                    "type": "ai_bridge",
                    "units": "mVoltsPerVolt",
                    "channel": 1048587,
                    "port": 5,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 1,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "9AvgGUrtyvw",
                    "channel": 1048588,
                    "port": 6,
                    "type": "ai_current",
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "units": "Amps",
                    "shunt_resistor_loc": "Default",
                    "ext_shunt_resistor_val": 1,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "fo88BkNspw0",
                    "type": "ai_force_bridge_table",
                    "channel": 1048589,
                    "port": 7,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "Newtons",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 0,
                    "electrical_units": "mVoltsPerVolt",
                    "electrical_vals": [],
                    "physical_units": "Newtons",
                    "physical_vals": [],
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "FN8PbpvQvBt",
                    "type": "ai_force_bridge_two_point_lin",
                    "channel": 1048590,
                    "port": 8,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "units": "Newtons",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 0,
                    "electrical_units": "mVoltsPerVolt",
                    "physical_units": "Newtons",
                    "first_electrical_val": 0,
                    "first_physical_val": 0,
                    "second_electrical_val": 1,
                    "second_physical_val": 1,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "s3KtqxSs6cD",
                    "type": "ai_force_iepe",
                    "channel": 1048591,
                    "port": 9,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "units": "Newtons",
                    "sensitivity": 0,
                    "sensitivity_units": "mVoltsPerNewton",
                    "current_excit_source": "Internal",
                    "current_excit_val": 0,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "VNUF26p0JC2",
                    "type": "ai_microphone",
                    "channel": 1048592,
                    "port": 10,
                    "disabled": False,
                    "terminal_config": "Cfg_Default",
                    "mic_sensitivity": 0,
                    "max_snd_press_level": 0,
                    "current_excit_source": "Internal",
                    "current_excit_val": 0,
                    "units": "Pascals",
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "9b5IgxtRYIx",
                    "type": "ai_pressure_bridge_table",
                    "channel": 1048593,
                    "port": 11,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "PoundsPerSquareInch",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 0,
                    "electrical_units": "mVoltsPerVolt",
                    "electrical_vals": [],
                    "physical_units": "PoundsPerSquareInch",
                    "physical_vals": [],
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "i6dz8FDpPwp",
                    "type": "ai_resistance",
                    "channel": 1048594,
                    "port": 12,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "units": "Ohms",
                    "resistance_config": "2Wire",
                    "current_excit_source": "Internal",
                    "current_excit_val": 0,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "hfADiXS6IMR",
                    "type": "ai_strain_gauge",
                    "channel": 1048595,
                    "port": 13,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "terminal_config": "Cfg_Default",
                    "units": "Strain",
                    "strain_config": "FullBridgeI",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "gage_factor": 0,
                    "initial_bridge_voltage": 0,
                    "nominal_gage_resistance": 0,
                    "poisson_ratio": 0,
                    "lead_wire_resistance": 0,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "afSn8BOZ8Nv",
                    "type": "ai_temp_builtin",
                    "channel": 1048596,
                    "port": 14,
                    "disabled": False,
                    "units": "DegC",
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "LuzjMHtLTR9",
                    "type": "ai_torque_bridge_table",
                    "channel": 1048597,
                    "port": 15,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "NewtonMeters",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 0,
                    "electrical_units": "mVoltsPerVolt",
                    "electrical_vals": [],
                    "physical_units": "NewtonMeters",
                    "physical_vals": [],
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "IPJbBSbVf7F",
                    "type": "ai_torque_bridge_two_point_lin",
                    "channel": 1048598,
                    "port": 16,
                    "disabled": False,
                    "range": {"lower": 0, "upper": 1},
                    "units": "NewtonMeters",
                    "bridge_config": "FullBridge",
                    "voltage_excit_source": "Internal",
                    "voltage_excit_val": 0,
                    "nominal_bridge_resistance": 0,
                    "electrical_units": "mVoltsPerVolt",
                    "physical_units": "NewtonMeters",
                    "first_electrical_val": 0,
                    "first_physical_val": 0,
                    "second_electrical_val": 1,
                    "second_physical_val": 1,
                    "custom_scale": {"type": "none"},
                },
                {
                    "name": "",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "key": "ZayvFgaGurP",
                    "type": "ai_velocity_iepe",
                    "channel": 1048599,
                    "port": 17,
                    "disabled": False,
                    "terminal_config": "Cfg_Default",
                    "range": {"lower": 0, "upper": 1},
                    "units": "MetersPerSecond",
                    "sensitivity": 0,
                    "sensitivity_units": "MillivoltsPerMillimeterPerSecond",
                    "current_excit_source": "Internal",
                    "current_excit_val": 0,
                    "custom_scale": {"type": "none"},
                },
            ],
            "data_saving_disabled": False,
        }
        sy.ni.AnalogReadConfig.model_validate(data)

    def test_analog_read_channel_without_device(self) -> None:
        """Should leave the device of an analog input channel that names none absent."""
        ch = sy.ni.AIVoltageChannel.model_validate(
            {
                "type": "ai_voltage",
                "key": "k09AWoiyLxN",
                "channel": 1048582,
                "port": 0,
            }
        )
        assert ch.device is None

    def test_digital_output_channel_without_device(self) -> None:
        """Should leave the device of an output channel that names none absent."""
        ch = sy.ni.DOChannel.model_validate({"port": 0, "line": 1})
        assert ch.device is None

    @pytest.mark.parametrize(
        "task_type",
        [
            sy.ni.AnalogReadTask,
            sy.ni.AnalogWriteTask,
            sy.ni.CounterReadTask,
            sy.ni.DigitalReadTask,
            sy.ni.DigitalWriteTask,
        ],
    )
    def test_task_refuses_task_device(
        self,
        task_type: type[sy.ni.AnalogReadTask]
        | type[sy.ni.AnalogWriteTask]
        | type[sy.ni.CounterReadTask]
        | type[sy.ni.DigitalReadTask]
        | type[sy.ni.DigitalWriteTask],
    ) -> None:
        """Should tell the caller to set the device on each channel."""
        with pytest.raises(sy.ValidationError, match="Set device on each channel"):
            task_type(name="test", device=uuid4(), channels=[])

    @pytest.mark.parametrize(
        "task_type", [sy.ni.AnalogWriteTask, sy.ni.DigitalWriteTask]
    )
    def test_write_task_execution_rate_round_trip(
        self,
        task_type: type[sy.ni.AnalogWriteTask] | type[sy.ni.DigitalWriteTask],
    ) -> None:
        """Should keep the execution rate through the payload of the task."""
        assert task_type(name="test").config.execution_rate == sy.Rate(0)
        payload = task_type(name="test", execution_rate=2 * sy.Rate.KHZ).to_payload()
        assert payload.config["execution_rate"] == 2000
        tsk = task_type(
            sy.Task(name="test", type=task_type.TYPE, config=payload.config)
        )
        assert tsk.config.execution_rate == sy.Rate(2000)

    def test_analog_read_task_accepts_channel_tuple(self) -> None:
        """Should accept channels as a tuple and store them as a list."""
        ch = sy.ni.AIVoltageChannel(
            type="ai_voltage",
            device=UUID("474503CF-49FD-11EF-80E5-91C59E7C9645"),
            terminal_config="Cfg_Default",
            channel=1048582,
            port=0,
            range=spatial.ClosedBounds(lower=0, upper=1),
            custom_scale=sy.ni.NoneScale(type="none"),
        )
        tsk = sy.ni.AnalogReadTask(sample_rate=10, stream_rate=5, channels=(ch,))
        assert tsk.config.channels == [ch]

    def test_parse_analog_write_task(self) -> None:
        data = {
            "state_rate": 10,
            "channels": [
                {
                    "key": "AnalogOut1",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "type": "ao_voltage",
                    "disabled": False,
                    "cmd_channel": 1048610,
                    "state_channel": 1048611,
                    "port": 0,
                    "range": {"lower": -10.0, "upper": 10.0},
                    "units": "Volts",
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.AnalogWriteConfig.model_validate(data)

    def test_parse_counter_read_task(self) -> None:
        data = {
            "sample_rate": 1000,
            "stream_rate": 500,
            "channels": [
                {
                    "key": "CounterFreq1",
                    "type": "ci_frequency",
                    "disabled": False,
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "channel": 1048630,
                    "port": 0,
                    "range": {"lower": 0.0, "upper": 1000.0},
                    "units": "Hz",
                    "edge": "Rising",
                    "meas_method": "LowFreq1Ctr",
                    "meas_time": 1_000_000,
                    "divisor": 4,
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.CounterReadConfig.model_validate(data)

    def test_parse_counter_read_linear_velocity_task(self) -> None:
        data = {
            "sample_rate": 1000,
            "stream_rate": 500,
            "channels": [
                {
                    "key": "LinearVel1",
                    "type": "ci_velocity_linear",
                    "disabled": False,
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "channel": 1048631,
                    "port": 0,
                    "range": {"lower": 0.0, "upper": 100.0},
                    "units": "m/s",
                    "decoding_type": "X4",
                    "dist_per_pulse": 0.001,
                    "terminal_a": "",
                    "terminal_b": "",
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.CounterReadConfig.model_validate(data)

    def test_parse_counter_read_angular_velocity_task(self) -> None:
        data = {
            "sample_rate": 1000,
            "stream_rate": 500,
            "channels": [
                {
                    "key": "AngularVel1",
                    "type": "ci_velocity_angular",
                    "disabled": False,
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "channel": 1048632,
                    "port": 1,
                    "range": {"lower": 0.0, "upper": 10000.0},
                    "units": "RPM",
                    "decoding_type": "X4",
                    "pulses_per_rev": 1024,
                    "terminal_a": "",
                    "terminal_b": "",
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.CounterReadConfig.model_validate(data)

    def test_parse_counter_read_linear_position_task(self) -> None:
        data = {
            "sample_rate": 1000,
            "stream_rate": 500,
            "channels": [
                {
                    "key": "LinearPos1",
                    "type": "ci_position_linear",
                    "disabled": False,
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "channel": 1048633,
                    "port": 2,
                    "units": "Meters",
                    "decoding_type": "X4",
                    "dist_per_pulse": 0.001,
                    "initial_pos": 0.0,
                    "z_index_enabled": False,
                    "z_index_val": 0.0,
                    "z_index_phase": "AHighBHigh",
                    "terminal_a": "",
                    "terminal_b": "",
                    "terminal_z": "",
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.CounterReadConfig.model_validate(data)

    def test_parse_counter_read_angular_position_task(self) -> None:
        data = {
            "sample_rate": 1000,
            "stream_rate": 500,
            "channels": [
                {
                    "key": "AngularPos1",
                    "type": "ci_position_angular",
                    "disabled": False,
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "channel": 1048634,
                    "port": 3,
                    "units": "Degrees",
                    "decoding_type": "X4",
                    "pulses_per_rev": 1024,
                    "initial_angle": 0.0,
                    "z_index_enabled": False,
                    "z_index_val": 0.0,
                    "z_index_phase": "AHighBHigh",
                    "terminal_a": "",
                    "terminal_b": "",
                    "terminal_z": "",
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.CounterReadConfig.model_validate(data)

    def test_parse_counter_read_duty_cycle_task(self) -> None:
        data = {
            "sample_rate": 1000,
            "stream_rate": 500,
            "channels": [
                {
                    "key": "DutyCycle1",
                    "type": "ci_duty_cycle",
                    "disabled": False,
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "channel": 1048635,
                    "port": 4,
                    "range": {"lower": 0.0, "upper": 1.0},
                    "active_edge": "Rising",
                    "custom_scale": {"type": "none"},
                }
            ],
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.CounterReadConfig.model_validate(data)

    def test_parse_digital_read_task(self) -> None:
        data = {
            "channels": [
                {
                    "key": "5DSZbDQy6a4",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "disabled": False,
                    "port": 0,
                    "line": 1,
                    "channel": 1048601,
                }
            ],
            "sample_rate": 50,
            "stream_rate": 25,
            "data_saving_disabled": False,
            "auto_start": False,
        }
        sy.ni.DigitalReadConfig.model_validate(data)

    def test_parse_digital_write_task(self) -> None:
        data = {
            "state_rate": 10,
            "channels": [
                {
                    "key": "Xph3kNL7twt",
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "disabled": False,
                    "cmd_channel": 1048605,
                    "state_channel": 1048603,
                    "port": 0,
                    "line": 1,
                }
            ],
            "data_saving_disabled": False,
            "auto_start": True,
        }
        sy.ni.DigitalWriteConfig.model_validate(data)

    def test_analog_read_config_rates(self) -> None:
        """Test that AnalogReadConfig coerces crude rates and applies defaults."""
        config = sy.ni.AnalogReadConfig(
            sample_rate=sy.Rate(1000),
            stream_rate=sy.Rate(100),
            channels=[
                sy.ni.AIVoltageChannel(
                    type="ai_voltage",
                    key="test",
                    device=UUID("4c7d3a61-2e0b-4b8f-9a35-6d1e0f2b7c48"),
                    terminal_config="Cfg_Default",
                    channel=1234,
                    port=0,
                    range=spatial.ClosedBounds(lower=0, upper=10),
                    custom_scale=sy.ni.NoneScale(type="none"),
                )
            ],
        )
        assert config.sample_rate == sy.Rate(1000)
        assert config.stream_rate == sy.Rate(100)
        assert config.data_saving_disabled is False
        assert config.auto_start is False

    def test_counter_read_config_parses_channels(self) -> None:
        """Test that CounterReadConfig accepts counter channel models."""
        config = sy.ni.CounterReadConfig(
            sample_rate=sy.Rate(1000),
            stream_rate=sy.Rate(500),
            channels=[
                sy.ni.CIFrequencyChannel(
                    type="ci_frequency",
                    key="test",
                    device=UUID("4c7d3a61-2e0b-4b8f-9a35-6d1e0f2b7c48"),
                    channel=1234,
                    port=0,
                    range=spatial.ClosedBounds(lower=0, upper=1000),
                    units="Hz",
                    edge="Rising",
                    meas_method="LowFreq1Ctr",
                    meas_time=1 * sy.TimeSpan.MILLISECOND,
                    divisor=4,
                    custom_scale=sy.ni.NoneScale(type="none"),
                )
            ],
        )
        assert len(config.channels) == 1
        ch = config.channels[0]
        assert isinstance(ch, sy.ni.CIFrequencyChannel)
        assert ch.units == "Hz"

    def test_digital_read_config_parses_channels(self) -> None:
        """Test that DigitalReadConfig accepts digital input channel models."""
        config = sy.ni.DigitalReadConfig(
            sample_rate=sy.Rate(1000),
            stream_rate=sy.Rate(500),
            channels=[
                sy.ni.DIChannel(
                    key="test",
                    device=UUID("4c7d3a61-2e0b-4b8f-9a35-6d1e0f2b7c48"),
                    port=0,
                    line=0,
                    channel=1234,
                )
            ],
        )
        assert len(config.channels) == 1
        assert config.channels[0].line == 0

    def test_multi_device_duplicate_ports_allowed(self) -> None:
        """Channels on different devices can reuse the same port number."""
        sy.ni.AnalogReadConfig(
            channels=[
                sy.ni.AIVoltageChannel(
                    type="ai_voltage",
                    key="test1",
                    device=UUID("9b2e4f10-7c3d-4a61-8e5f-1a0b2c3d4e5f"),
                    terminal_config="Cfg_Default",
                    channel=1,
                    port=0,
                    range=spatial.ClosedBounds(lower=-10, upper=10),
                    custom_scale=sy.ni.NoneScale(type="none"),
                ),
                sy.ni.AIVoltageChannel(
                    type="ai_voltage",
                    key="test2",
                    device=UUID("0f1e2d3c-4b5a-4968-8776-5a4b3c2d1e0f"),
                    terminal_config="Cfg_Default",
                    channel=2,
                    port=0,
                    range=spatial.ClosedBounds(lower=-10, upper=10),
                    custom_scale=sy.ni.NoneScale(type="none"),
                ),
            ],
        )

    def test_func_gen_channel_keeps_a_positive_frequency(self) -> None:
        ch = sy.ni.AOFuncGenChannel(port=0, frequency=12.5)
        assert ch.frequency == 12.5

    @pytest.mark.parametrize("frequency", [0, -5])
    def test_func_gen_channel_rejects_a_frequency_that_is_not_positive(
        self, frequency: float
    ) -> None:
        with pytest.raises(ValidationError):
            sy.ni.AOFuncGenChannel(port=0, frequency=frequency)

    def test_func_gen_channel_requires_a_frequency(self) -> None:
        with pytest.raises(ValidationError):
            sy.ni.AOFuncGenChannel.model_validate({"port": 0})

    def test_invalid_channel_type_rejected(self) -> None:
        """An unknown channel type discriminator fails validation."""
        with pytest.raises(ValidationError):
            sy.ni.AnalogReadConfig.model_validate(
                {
                    "sample_rate": 100,
                    "stream_rate": 25,
                    "channels": [{"type": "not_a_channel", "key": "test"}],
                }
            )

    def test_deprecated_built_in_cjc(self) -> None:
        """Should alias the deprecated BuiltInCJC to BuiltinCJC."""
        assert sy.ni.BuiltInCJC is sy.ni.BuiltinCJC


@pytest.mark.ni
class TestNIHardware:
    @pytest.mark.parametrize("rate", [0, -1, math.inf, math.nan])
    def test_reject_invalid_minimum_analog_input_rate(self, rate: float) -> None:
        with pytest.raises(ValidationError):
            sy.ni.device.Hardware.model_validate({"ai_min_rate": rate})

    def test_leave_absent_minimum_analog_input_rate_absent(self) -> None:
        hardware = sy.ni.device.Hardware.model_validate({})
        assert hardware.ai_min_rate is None

    @pytest.mark.parametrize("rate", [0, -1])
    def test_reject_invalid_maximum_analog_input_rate(self, rate: float) -> None:
        with pytest.raises(ValidationError):
            sy.ni.device.Hardware.model_validate({"ai_max_single_channel_rate": rate})

    def test_leave_unsupported_maximum_analog_input_rate_absent(self) -> None:
        hardware = sy.ni.device.Hardware.model_validate({})
        assert hardware.ai_max_single_channel_rate is None

    def test_reject_unknown_analog_input_channel_type(self) -> None:
        with pytest.raises(ValidationError):
            sy.ni.device.Hardware.model_validate(
                {"analog_inputs": [{"port": 0, "types": ["ai_bogus"]}]}
            )


@pytest.mark.ni
class TestNIDeviceHelpers:
    """Tests for NI Device class."""

    def test_device_creates_correct_structure(self) -> None:
        """Test that Device class creates the expected properties."""
        device = sy.ni.Device(
            identifier="test_device_01",
            name="Test Device",
            model="NI 9205",
            location="cDAQ1/dev_mod1",
            rack=1,
        )

        assert isinstance(device.properties, dict)
        assert "identifier" in device.properties
        assert device.properties["identifier"] == "test_device_01"

    def test_device_with_different_identifiers(self) -> None:
        """Test Device class with various identifier formats."""
        test_cases = [
            "ni_9205",
            "cDAQ1/dev_mod1",
            "USB-6008",
            "my_custom_id",
        ]

        for identifier in test_cases:
            device = sy.ni.Device(
                identifier=identifier,
                name="Test",
                model="NI 9205",
                location="cDAQ1/dev_mod1",
                rack=1,
            )
            props = device.properties
            assert props["identifier"] == identifier

    def test_device_sets_make(self, client: sy.Synnax) -> None:
        """Test that Device class automatically sets make to 'NI'."""
        rack = client.racks.retrieve_embedded_rack()

        device = sy.ni.Device(
            identifier="dev_mod1",
            name="Test NI Device",
            model="NI 9205",
            location="cDAQ1/dev_mod1",
            rack=rack.key,
        )

        created_device = client.devices.create(device)

        assert created_device.make == sy.ni.MAKE
        assert created_device.make == "NI"
        assert created_device.name == "Test NI Device"
        assert created_device.model == "NI 9205"
        assert created_device.location == "cDAQ1/dev_mod1"

    def test_device_auto_generates_key(self, client: sy.Synnax) -> None:
        """Test that Device class auto-generates a UUID key if not provided."""
        rack = client.racks.retrieve_embedded_rack()

        device = sy.ni.Device(
            identifier="dev_mod2",
            name="Test NI Device Auto Key",
            model="NI 9205",
            location="cDAQ1/dev_mod2",
            rack=rack.key,
        )

        created_device = client.devices.create(device)

        assert created_device.key is not None
        assert len(created_device.key) > 0
        # UUID format check (basic)
        assert "-" in created_device.key or len(created_device.key) > 10

    def test_device_with_explicit_key(self, client: sy.Synnax) -> None:
        """Test that Device class accepts an explicit key."""
        rack = client.racks.retrieve_embedded_rack()
        explicit_key = f"my-explicit-ni-key-{random_name()}"

        device = sy.ni.Device(
            identifier="dev_mod3",
            key=explicit_key,
            name="Test NI Device Explicit Key",
            model="NI 9205",
            location="cDAQ1/dev_mod3",
            rack=rack.key,
        )

        created_device = client.devices.create(device)

        assert created_device.key == explicit_key

    def test_device_properties_parsing(self, client: sy.Synnax) -> None:
        """Test that device properties are correctly stored and retrieved."""
        rack = client.racks.retrieve_embedded_rack()
        test_identifier = "test_ni_module_01"

        device = sy.ni.Device(
            identifier=test_identifier,
            name="Test NI Props",
            model="NI 9205",
            location="cDAQ1/dev_mod4",
            rack=rack.key,
        )

        created_device = client.devices.create(device)

        assert "identifier" in created_device.properties
        assert created_device.properties["identifier"] == test_identifier

    def test_create_device_using_ni_module_directly(self, client: sy.Synnax) -> None:
        """Test that ni.Device works when imported via module."""
        rack = client.racks.retrieve_embedded_rack()

        device = sy.ni.Device(
            identifier="dev_mod5",
            name="Test via ni module",
            model="NI 9205",
            location="cDAQ1/dev_mod5",
            rack=rack.key,
        )

        created_device = client.devices.create(device)

        assert created_device.make == "NI"
        assert created_device.name == "Test via ni module"

    def test_device_has_properties_set(self) -> None:
        """Test that ni.Device sets properties correctly."""
        device = sy.ni.Device(
            identifier="test_id",
            name="Test Device",
            model="NI 9205",
            location="cDAQ1/dev_mod1",
            rack=1,
        )
        assert isinstance(device.properties, dict)
        assert device.properties["identifier"] == "test_id"


@pytest.mark.ni
class TestNIResources:
    """Tests for the NI device and chassis resources."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")

    def test_device_defaults(self) -> None:
        device = sy.ni.device.Device(
            rack=1, name="PXI-6255", resource_name="Mod1", model="PXI-6255"
        )
        assert device.serial is None
        assert device.identifier is None
        assert device.chassis is None
        assert device.analog_input == sy.ni.device.AnalogInputPorts()
        assert device.analog_output == {}

    def test_device_requires_a_resource_name(self) -> None:
        with pytest.raises(ValidationError):
            sy.ni.device.Device.model_validate(
                {"rack": 1, "name": "PXI-6255", "model": "PXI-6255"}
            )

    def test_device_port_maps_parse_integer_keys(self) -> None:
        device = sy.ni.device.Device.model_validate(
            {
                "rack": 1,
                "name": "PXI-6255",
                "resource_name": "Mod1",
                "model": "PXI-6255",
                "analog_input": {"index": 1, "channels": {"3": 2}},
                "digital_output": {
                    "0": {"state_index": 4, "lines": {"7": {"command": 5, "state": 6}}}
                },
            }
        )
        assert device.analog_input.channels == {3: 2}
        assert device.digital_output[0].lines[7].state == 6

    def test_device_resource_id(self) -> None:
        assert sy.ni.device.resource_id(self.KEY).type == "ni_device"
        assert sy.ni.device.resource_id(self.KEY).key == str(self.KEY)

    def test_chassis_resource_id(self) -> None:
        assert sy.ni.chassis.resource_id(self.KEY).type == "ni_chassis"
        assert sy.ni.chassis.resource_id(self.KEY).key == str(self.KEY)

    def test_chassis_requires_a_resource_name(self) -> None:
        with pytest.raises(ValidationError):
            sy.ni.chassis.Chassis.model_validate(
                {"rack": 1, "name": "PXIe-1071", "model": "1071", "serial": "01A"}
            )

    def test_chassis_serial_defaults_to_empty(self) -> None:
        chassis = sy.ni.chassis.Chassis(
            rack=1, name="PXIe-1071", model="1071", resource_name="Mod1"
        )
        assert chassis.serial == ""


@pytest.mark.ni
class TestMinMaxVal:
    def test_lifts_min_val_and_max_val_into_range(self) -> None:
        """Should read the min_val and max_val keywords with a deprecation warning."""
        # The old keywords are not in the typed signature, so they go through a dict.
        kwargs: dict[str, Any] = {
            "port": 0,
            "channel": 1,
            "min_val": -10,
            "max_val": 10,
        }
        with pytest.warns(DeprecationWarning, match="min_val") as record:
            ch = sy.ni.AIVoltageChannel(**kwargs)
        assert ch.range == spatial.ClosedBounds(lower=-10, upper=10)
        assert record[0].filename == __file__

    def test_keeps_the_default_for_a_missing_end(self) -> None:
        """Should take the default of the channel type for an end not given."""
        with pytest.warns(DeprecationWarning, match="min_val"):
            ch = sy.ni.CIFrequencyChannel.model_validate(
                {"port": 0, "channel": 1, "max_val": 500}
            )
        assert ch.range == spatial.ClosedBounds(lower=2, upper=500)

    def test_rejects_range_with_min_val(self) -> None:
        """Should refuse both spellings of the range at once."""
        with pytest.raises(TypeError):
            sy.ni.AIVoltageChannel.model_validate(
                {
                    "port": 0,
                    "channel": 1,
                    "range": {"lower": 0, "upper": 1},
                    "min_val": -10,
                }
            )
