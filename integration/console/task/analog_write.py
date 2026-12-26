#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.page import PageType
from console.task.channels.analog_output import Current, Voltage
from console.task.ni import NITask


class AnalogWrite(NITask[Voltage | Current]):
    """NI Analog Write/Output Task automation interface."""

    page_type: PageType = "ni_analog_write"
    pluto_label: str = ".console-task-configure--ni_analog_write"

    def set_parameters(
        self,
        *,
        task_name: str | None = None,
        data_saving: bool | None = None,
        auto_start: bool | None = None,
        sample_rate: float | None = None,
        stream_rate: float | None = None,
        state_update_rate: float | None = None,
    ) -> None:
        """Set the parameters for the NI AO task.

        :param task_name: The name of the task.
        :param data_saving: Whether to save data to the Core.
        :param auto_start: Whether to start the task automatically.
        :param sample_rate: The sample rate for the AO task.
        :param stream_rate: The stream rate for the AO task.
        :param state_update_rate: The state update rate for the AO task.
        """

        super().set_parameters(
            task_name=task_name,
            data_saving=data_saving,
            auto_start=auto_start,
            sample_rate=sample_rate,
            stream_rate=stream_rate,
        )

        if state_update_rate is not None:
            self.layout.fill_input_field("State update rate", str(state_update_rate))
