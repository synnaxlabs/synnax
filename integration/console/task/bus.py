#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Task pages of the bus integrations: serial, TCP, and UDP. Their forms are the same
but for the device field."""

import re

from playwright.sync_api import Locator, expect

from console.page import PageType
from console.task.panes import PanesTask
from framework.utils import escape_role_name

_FIELD_NAME_SELECTOR = ".console-field-pointer"
_FRAMING_SELECTOR = ".console-icd-editor__framing"
# The format of a message, as the tree item that reads or sends it shows it.
_TEXT_KIND = "TEXT"


class BusTask(PanesTask):
    """Shared bus read and write page. The tree lists each entry or target, with the
    fields of its message beneath it. Each one reads or sends a message of an ICD."""

    device_label: str

    def _source(self) -> Locator:
        """The first entry or target."""
        return self._list().locator('[role="treeitem"][aria-level="1"]').first

    def _input(self, label: str) -> Locator:
        """The details input labeled label, which a required field marks with "*"."""
        name = re.compile(rf"^{escape_role_name(label)}( \*)?$")
        return self._details().get_by_role("textbox", name=name).first

    def _fill(self, label: str, value: str) -> None:
        """Fill the details input label and blur it so the form takes the value."""
        field = self._input(label)
        field.fill(value)
        self.page.keyboard.press("Tab")
        expect(field).to_have_value(value, timeout=5000)

    def pick_device(self, name: str) -> None:
        """Pick the device the task talks to and wait for the form body.

        :param name: Name of the device.
        """
        self.select_device(self.device_label, name=name)
        self._add_button().wait_for(state="visible", timeout=10000)

    def add_text_message(self) -> None:
        """Add an entry or target, which reads or sends a new message of an ICD named
        after the device, and make that message a text message."""
        self._add_button().click()
        self._source().wait_for(state="visible", timeout=5000)
        item = self.layout.input_item(self._details(), "Message format").first
        item.get_by_role("button").first.click()
        option = self.layout.dialog.get_by_role("option", name="Create text message")
        option.first.click()
        expect(self._source()).to_contain_text(_TEXT_KIND, timeout=5000)

    def add_field(self, name: str, *, position: int) -> None:
        """Add a field to the message of the first entry or target, at a position of
        each line.

        :param name: Name of the field.
        :param position: Position of the field among the delimited values of a line.
        """
        self._source().click()
        self._details().get_by_role("button", name="Add field", exact=True).click()
        expect(self._input("Name")).to_be_visible(timeout=5000)
        self._fill("Name", name)
        self._fill("Position", str(position))
        expect(self._field(name)).to_be_visible(timeout=5000)

    def _field(self, name: str) -> Locator:
        return (
            self._list()
            .locator(_FIELD_NAME_SELECTOR)
            .get_by_text(name, exact=True)
            .first
        )

    def fields(self) -> list[str]:
        """Return the name of each listed field, in order."""
        names = self._list().locator(_FIELD_NAME_SELECTOR).all_inner_texts()
        return [n.strip() for n in names]

    def set_prefix(self, prefix: str) -> None:
        """Give the text message of the first entry or target a prefix, in its Frame
        section.

        :param prefix: The text that starts each line of the message.
        """
        self._source().click()
        self._fill("Prefix", prefix)

    def set_delimited_framing(self, icd_name: str) -> None:
        """Open the ICD of the first entry or target in the editor, give it delimited
        framing, and return to the task.

        :param icd_name: Name of the ICD, which names the tab of the editor.
        """
        self._source().click()
        self._details().get_by_role("button", name="Open in editor", exact=True).click()
        framing = self.page.locator(_FRAMING_SELECTOR)
        framing.wait_for(state="visible", timeout=10000)
        type_ = self.layout.input_item(framing, "Type").first
        type_.get_by_role("button").first.click()
        self.layout.select_from_dropdown("Delimited", exact=True)
        delimiter = self.layout.input_item(framing, "Delimiter").first
        expect(delimiter).to_be_visible(timeout=5000)
        self.layout.close_tab(icd_name)
        self.layout.select_tab(self.page_name)
        self._source().wait_for(state="visible", timeout=5000)


class BusRead(BusTask):
    """Bus read task page. Each entry is named after its ICD."""

    add_label = "Add entry"


class BusWrite(BusTask):
    """Bus write task page. Each target is named after the message it sends, and each
    of its fields takes a command channel, a fixed value, or its default."""

    add_label = "Add target"

    def bind_channel(self, field: str) -> None:
        """Fill a listed field from a command channel, which deploying creates.

        :param field: Name of the field.
        """
        self._field(field).click()
        source = self._details().get_by_role("group", name="Source", exact=True)
        channel = source.get_by_role("button", name="Channel", exact=True)
        if channel.get_attribute("aria-pressed") != "true":
            channel.click()
        expect(channel).to_have_attribute("aria-pressed", "true", timeout=5000)


class TCPRead(BusRead):
    """TCP read task page."""

    page_type: PageType = "tcp_read"
    pluto_label: str = ".console-task-configure--tcp_read"
    device_label = "TCP device"


class TCPWrite(BusWrite):
    """TCP write task page."""

    page_type: PageType = "tcp_write"
    pluto_label: str = ".console-task-configure--tcp_write"
    device_label = "TCP device"
