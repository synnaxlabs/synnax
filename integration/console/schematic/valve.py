#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from playwright.sync_api import Locator

from console.schematic.symbol import Properties, Symbol


class Valve(Symbol):
    """Schematic valve symbol"""

    _symbol_group: str | None = "Valves"

    def __init__(
        self,
        *,
        label: str,
        state_channel: str | None = None,
        command_channel: str | None = None,
        show_control_chip: bool = True,
        activation_delay: float | None = None,
        symbol_type: str = "Generic",
        rotatable: bool = True,
    ):
        """Initialize a valve symbol with configuration.

        :param label: Display label for the symbol
        :param state_channel: Channel name for valve state. Defaults to no channel.
        :param command_channel: Channel name for valve commands. Defaults to no
            channel.
        :param show_control_chip: Whether to show the control chip (optional)
        :param activation_delay: Milliseconds the valve must be held before it actuates
            (optional)
        :param symbol_type: The type of symbol (default: "Valve")
        :param rotatable: Whether the symbol can be rotated (default: True)
        """
        super().__init__(label=label, symbol_type=symbol_type, rotatable=rotatable)
        self.state_channel = state_channel
        self.command_channel = command_channel
        self.show_control_chip = show_control_chip
        self.activation_delay = activation_delay

    def _apply_properties(self) -> None:
        """Apply valve configuration after being added to schematic."""
        self.set_properties(
            state_channel=self.state_channel,
            command_channel=self.command_channel,
            show_control_chip=self.show_control_chip,
            activation_delay=self.activation_delay,
        )

    def set_properties(
        self,
        *,
        state_channel: str | None = None,
        command_channel: str | None = None,
        show_control_chip: bool | None = None,
        activation_delay: float | None = None,
    ) -> None:
        """Set the channels of the valve's state and its click settings."""
        if state_channel is not None or command_channel is not None:
            self.bind_state(channel=state_channel, command=command_channel)
        if show_control_chip is None and activation_delay is None:
            return
        self.open_form_tab("control")
        if activation_delay is not None:
            self.layout.fill_input_field("Delay", str(activation_delay))
            self.page.keyboard.press("Enter")
        if show_control_chip is not None:
            chip_toggle = self._control_chip_toggle()
            if chip_toggle.is_checked() != show_control_chip:
                chip_toggle.click()

    def get_properties(self, *, tab: str = "Control") -> Properties:
        """Get the channels of the valve's state and its control chip."""
        state_channel, command_channel = self.state_channels()
        self.open_form_tab("control")
        return {
            "state_channel": state_channel,
            "command_channel": command_channel,
            "show_control_chip": self._control_chip_toggle().is_checked(),
        }

    def _control_chip_toggle(self) -> Locator:
        return (
            self.page.locator("text=Control chip")
            .locator("..")
            .locator("input[type='checkbox']")
        )

    def press(self) -> None:
        """Press button."""
        self._disable_edit_mode()
        self.click()

    def open(self) -> None:
        """Press if closed, do nothing if open"""
        raise NotImplementedError("Not implemented")

    def close(self) -> None:
        """Press if open, do nothing if closed"""
        raise NotImplementedError("Not implemented")
