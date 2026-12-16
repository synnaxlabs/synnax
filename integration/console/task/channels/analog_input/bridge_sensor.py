#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from typing import Unpack

import synnax as sy
from console.layout import LayoutClient
from console.task.channels.analog import Analog, Options


class SensorOptions[U: str](Options, total=False):
    """Options that every force, pressure, and torque bridge channel type accepts. U
    is the type of the units of the quantity."""

    units: U | None
    bridge_configuration: sy.ni.BridgeConfig | None
    resistance: float | None
    excitation_source: sy.ni.ExcitationSource | None
    excitation_value: float | None
    physical_units: U | None
    electrical_units: sy.ni.ElectricalUnits | None


class Sensor[U: str](Analog):
    """Base class for the force, pressure, and torque bridge channel types of NI
    analog read tasks. A subclass sets the label of the units field of its quantity."""

    units_label: str

    def __init__(
        self,
        layout: LayoutClient,
        name: str,
        device: str,
        *,
        units: U | None = None,
        bridge_configuration: sy.ni.BridgeConfig | None = None,
        resistance: float | None = None,
        excitation_source: sy.ni.ExcitationSource | None = None,
        excitation_value: float | None = None,
        physical_units: U | None = None,
        electrical_units: sy.ni.ElectricalUnits | None = None,
        **kwargs: Unpack[Options],
    ) -> None:
        super().__init__(layout=layout, name=name, device=device, **kwargs)
        self._configure_dropdown(self.units_label, units)
        self._configure_dropdown("Bridge configuration", bridge_configuration)
        self._configure_input("Nominal bridge resistance", resistance)
        self._configure_dropdown("Voltage excitation source", excitation_source)
        self._configure_input("Voltage excitation value", excitation_value)
        self._configure_dropdown("Physical units", physical_units)
        self._configure_dropdown("Electrical units", electrical_units)


class TwoPointLinearSensor[U: str](Sensor[U]):
    """Base class for the bridge channel types that scale by two calibration points."""

    def __init__(
        self,
        layout: LayoutClient,
        name: str,
        device: str,
        *,
        physical_value_one: float | None = None,
        physical_value_two: float | None = None,
        electrical_value_one: float | None = None,
        electrical_value_two: float | None = None,
        **kwargs: Unpack[SensorOptions[U]],
    ) -> None:
        super().__init__(layout=layout, name=name, device=device, **kwargs)
        self._configure_input("Physical value one", physical_value_one)
        self._configure_input("Physical value two", physical_value_two)
        self._configure_input("Electrical value one", electrical_value_one)
        self._configure_input("Electrical value two", electrical_value_two)


class ForceBridgeTable(Sensor[sy.ni.ForceUnits]):
    chan_type = "Force bridge table"
    units_label = "Force units"


class ForceBridgeTwoPointLinear(TwoPointLinearSensor[sy.ni.ForceUnits]):
    chan_type = "Force bridge two-point linear"
    units_label = "Force units"


class PressureBridgeTable(Sensor[sy.ni.PressureUnits]):
    chan_type = "Pressure bridge table"
    units_label = "Pressure units"


class PressureBridgeTwoPointLinear(TwoPointLinearSensor[sy.ni.PressureUnits]):
    chan_type = "Pressure bridge two-point linear"
    units_label = "Pressure units"


class TorqueBridgeTable(Sensor[sy.ni.TorqueUnits]):
    chan_type = "Torque bridge table"
    units_label = "Torque units"


class TorqueBridgeTwoPointLinear(TwoPointLinearSensor[sy.ni.TorqueUnits]):
    chan_type = "Torque bridge two-point linear"
    units_label = "Torque units"
