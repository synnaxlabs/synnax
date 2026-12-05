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


class Accelerometer(Analog):
    """
    Accelerometer channel type for NI analog read tasks.

    Supported kwargs (in addition to Analog base kwargs):
        sensitivity (float): Accelerometer sensitivity value
        units (str): "mVoltsPerG" or "VoltsPerG"
        excitation_source (str): "Internal", "External", or "None"
        excitation_value (float): Current excitation value
    """

    def __init__(
        self,
        layout: LayoutClient,
        name: str,
        device: str,
        *,
        sensitivity: float | None = None,
        units: sy.ni.AccelSensitivityUnits | None = None,
        excitation_source: sy.ni.ExcitationSource | None = None,
        current_excitation_value: float | None = None,
        **kwargs: Unpack[Options],
    ) -> None:
        super().__init__(
            layout=layout,
            name=name,
            device=device,
            chan_type="Accelerometer",
            **kwargs,
        )

        self._configure_input("Sensitivity", sensitivity)

        self._configure_symbol_dropdown("V/g", units)

        self._configure_dropdown("Current excitation source", excitation_source)
        self._configure_input("Current excitation value", current_excitation_value)
