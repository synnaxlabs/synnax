#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from console.schematic.symbol import Symbol


class Select(Symbol):
    """Schematic select symbol (dropdown, Set button, and optional read-back)"""

    _enumeration_tab: str = "control"

    def __init__(
        self,
        *,
        label: str,
        channel_name: str,
        state_channel_name: str | None = None,
        enumeration: str | None = None,
    ):
        """Initialize a select symbol with configuration.

        :param label: Display label for the symbol
        :param channel_name: Channel name for the select output
        :param state_channel_name: Channel name for the read-back (optional)
        :param enumeration: Name of the enumeration whose entries the symbol draws
        """
        super().__init__(label=label, symbol_type="Select")
        self.channel_name = channel_name
        self.state_channel_name = state_channel_name
        self.enumeration = enumeration

    def _apply_properties(self) -> None:
        self.bind_output(command=self.channel_name, state=self.state_channel_name)
        if self.enumeration is not None:
            self.set_enumeration(self.enumeration)

    def send(self, option_name: str) -> None:
        """Select an option from the dropdown and click Set.

        :param option_name: The display name of the option to select
        """
        self._disable_edit_mode()
        self.notifications.close_all()
        self.page.wait_for_timeout(300)

        trigger = self.locator.locator(".lyra-dialog__trigger").first
        trigger.click()
        self.layout.select_from_dropdown(option_name)

        set_button = self.locator.locator("button").filter(has_text="Set")
        set_button.click(timeout=2000)
