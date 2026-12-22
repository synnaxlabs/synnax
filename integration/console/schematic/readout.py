#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.notifications import click_past
from console.schematic.symbol import Properties, Symbol
from x.notation import Notation

_NOTATION_LABELS: dict[Notation, str] = {
    "standard": "Standard",
    "scientific": "Scientific",
    "engineering": "Engineering",
}


class Readout(Symbol):
    """Schematic readout symbol, which shows the latest sample of a channel"""

    _symbol_group: str | None = "General"

    def __init__(
        self,
        *,
        label: str,
        channel_name: str,
        notation: Notation | None = None,
        precision: int | None = None,
        averaging_window: int | None = None,
        stale_timeout: int | None = None,
        enumeration: str | None = None,
    ):
        """Initialize a readout symbol with configuration.

        :param label: Display label for the symbol
        :param channel_name: Name of the channel that the symbol shows
        :param notation: Number notation format (optional)
        :param precision: Decimal precision (optional)
        :param averaging_window: Averaging window size (optional)
        :param stale_timeout: Timeout for stale data in milliseconds (optional)
        :param enumeration: Name of the enumeration whose entries name the number. The
            symbol then has no notation, precision, or averaging window.
        """
        super().__init__(label=label, symbol_type="Readout", rotatable=False)
        self.channel_name = channel_name
        self.notation = notation
        self.precision = precision
        self.averaging_window = averaging_window
        self.stale_timeout = stale_timeout
        self.enumeration = enumeration

    def _apply_properties(self) -> None:
        self.set_properties(
            channel_name=self.channel_name,
            notation=self.notation,
            precision=self.precision,
            averaging_window=self.averaging_window,
            stale_timeout=self.stale_timeout,
        )
        if self.enumeration is not None:
            self.set_enumeration(self.enumeration)

    def set_properties(
        self,
        *,
        channel_name: str | None = None,
        notation: Notation | None = None,
        precision: int | None = None,
        averaging_window: int | None = None,
        stale_timeout: int | None = None,
    ) -> None:
        """Set the channel and the telemetry settings of the symbol."""
        self.click()

        # Always enforce label = channel_name for easy identification
        if channel_name is not None:
            self.set_label(channel_name)

        self.open_properties_tab()
        click_past(self.page.get_by_text("Telemetry"))

        if channel_name is not None:
            self.set_channel(section="Source", channel_name=channel_name)

        if notation is not None:
            self.layout.click_btn("Notation")
            self.page.get_by_text(_NOTATION_LABELS[notation]).click()

        if precision is not None:
            self.layout.fill_input_field("Precision", str(precision))
            self.page.keyboard.press("Enter")

        if averaging_window is not None:
            self.layout.fill_input_field("Averaging window", str(averaging_window))
            self.page.keyboard.press("Enter")

        if stale_timeout is not None:
            self.layout.fill_input_field("Timeout", str(stale_timeout))
            self.page.keyboard.press("Enter")

    def get_properties(self, *, tab: str = "Telemetry") -> Properties:
        """Get the current properties of the symbol"""
        super().get_properties(tab=tab)

        props: Properties = {
            "channel": "",
            "precision": -1,
            "averaging_window": -1,
            "stale_timeout": -1,
        }

        channel_display = (
            self.page.locator('text="Channel"').locator("..").locator("button")
        )
        if channel_display.count() > 0:
            props["channel"] = channel_display.inner_text().strip()

        props["precision"] = int(self.layout.get_input_field("Precision"))

        props["averaging_window"] = int(self.layout.get_input_field("Averaging window"))

        props["stale_timeout"] = int(self.layout.get_time_span_field("Timeout").seconds)

        selected = self.layout.get_selected_button(list(_NOTATION_LABELS.values()))
        props["notation"] = next(
            notation
            for notation, label in _NOTATION_LABELS.items()
            if label == selected
        )

        return props

    def get_name(self) -> str:
        """Read the name that the symbol shows for the number of its channel.

        :returns: The name of the entry, two dashes with no data, or blank when the
            symbol shows a number.
        """
        self._disable_edit_mode()
        content = self.locator.locator(".pluto-readout__content").first
        return content.inner_text().strip()

    def wait_for_name(self, expected: str, timeout: float = 5.0) -> None:
        """Wait until the symbol shows the name of an entry.

        :param expected: The name to wait for.
        :param timeout: Seconds to wait.
        :raises AssertionError: If the name does not show within the timeout.
        """

        def shown() -> bool | None:
            return True if self.get_name() == expected else None

        sy.poll(shown, timeout=timeout, interval=0.25)
        actual = self.get_name()
        assert actual == expected, (
            f"Readout name mismatch after {timeout}s: "
            f"expected '{expected}', got '{actual}'"
        )
