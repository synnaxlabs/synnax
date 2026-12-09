#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""Base page of the task forms that list items in one pane and edit the selected item
in a details pane: Kafka, MQTT, and the bus integrations."""

from playwright.sync_api import Locator

from console.task_page import TaskPage

_LIST_SELECTOR = ".console-panes__list"
_DETAILS_SELECTOR = ".console-details__form"


class PanesTask(TaskPage):
    """Task page with a list pane and a details pane."""

    # The label of the button that adds an item to the list.
    add_label: str

    def _list(self) -> Locator:
        return self._pane().locator(_LIST_SELECTOR).first

    def _details(self) -> Locator:
        return self._pane().locator(_DETAILS_SELECTOR).first

    def _add_button(self) -> Locator:
        # The empty details pane shows an action of the same name.
        return self._list().get_by_role("button", name=self.add_label, exact=True)
