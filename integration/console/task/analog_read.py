#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.page import PageType
from console.task.channels.analog_input import (
    RTD,
    Accelerometer,
    Bridge,
    Current,
    ForceBridgeTable,
    ForceBridgeTwoPointLinear,
    ForceIEPE,
    Microphone,
    PressureBridgeTable,
    PressureBridgeTwoPointLinear,
    Resistance,
    StrainGauge,
    TemperatureBuiltinSensor,
    Thermocouple,
    TorqueBridgeTable,
    TorqueBridgeTwoPointLinear,
    VelocityIEPE,
    Voltage,
)
from console.task.ni import NITask

type _Channel = (
    Accelerometer
    | Bridge
    | Current
    | ForceBridgeTable
    | ForceBridgeTwoPointLinear
    | ForceIEPE
    | Microphone
    | PressureBridgeTable
    | PressureBridgeTwoPointLinear
    | Resistance
    | RTD
    | StrainGauge
    | TemperatureBuiltinSensor
    | Thermocouple
    | TorqueBridgeTable
    | TorqueBridgeTwoPointLinear
    | VelocityIEPE
    | Voltage
)


class AnalogRead(NITask[_Channel]):
    """NI Analog Read/Input Task automation interface."""

    page_type: PageType = "ni_analog_read"
    pluto_label: str = ".console-task-configure--ni_analog_read"
