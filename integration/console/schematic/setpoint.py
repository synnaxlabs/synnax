#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from console.schematic.symbol import Symbol


class Setpoint(Symbol):
    """Schematic setpoint/control symbol"""

    def __init__(
        self,
        *,
        label: str,
        channel_name: str,
        state_channel_name: str | None = None,
        symbol_type: str = "Setpoint",
    ):
        """Initialize a setpoint symbol with configuration.

        :param label: Display label for the symbol
        :param channel_name: Channel name for the setpoint
        :param state_channel_name: Channel name for the read-back (optional)
        :param symbol_type: The type of symbol (default: "Setpoint")
        """
        super().__init__(label=label, symbol_type=symbol_type)
        self.channel_name = channel_name
        self.state_channel_name = state_channel_name

    def _apply_properties(self) -> None:
        self.bind_output(command=self.channel_name, state=self.state_channel_name)

    def set_value(self, value: float) -> None:
        self._disable_edit_mode()
        self.notifications.close_all()
        self.click()

        value_input = self.locator.locator("input[type='number'], input").first
        value_input.fill(str(value))
        set_button = self.locator.locator("button").filter(has_text="Set")
        set_button.click(timeout=500)
