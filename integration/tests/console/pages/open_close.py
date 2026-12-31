#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

from console.case import ConsoleCase
from console.page import PageType
from framework.hardware_case import HardwareCase
from x import random_name


class OpenClose(HardwareCase, ConsoleCase):
    """
    Test creating and closing pages
    """

    _page_names: list[str]
    _task_names: list[str]

    def setup(self) -> None:
        super().setup()
        self._page_names = []
        self._task_names = []
        self._pages_deleted = False

    def run(self) -> None:
        """
        Test Opening and closing pages
        """
        console = self.console

        self.log("(1/2) Create pages by cmd palette")
        self.open_and_close(console.pages.create_by_command_palette)

        self.log("(2/2) Create pages by (+) button")
        self.open_and_close(console.pages.create_by_new_page_button)

        remaining = console.layout.tab_names()
        assert not remaining, f"Some pages were not closed: {remaining}"

        console.pages.delete_many(self._page_names)
        self._pages_deleted = True

    def open_and_close(self, create: Callable[[PageType, str], object]) -> None:
        """Create one page of each type with ``create``, then close the pages. A closed
        page keeps its name in the project, so each call uses new names."""
        suffix = random_name()
        project_pages: list[tuple[PageType, str]] = [
            ("schematic", f"Sch_{suffix}"),
            ("lineplot", f"LinePlt_{suffix}"),
            ("log", f"LogPg_{suffix}"),
            ("table", f"TablePg_{suffix}"),
        ]
        task_pages: list[tuple[PageType, str]] = [
            ("ni_analog_read", f"NIAR_{suffix}"),
            ("ni_analog_write", f"NIAW_{suffix}"),
            ("ni_digital_read", f"NIDR_{suffix}"),
            ("ni_digital_write", f"NIDW_{suffix}"),
            ("labjack_read", f"LJRead_{suffix}"),
            ("labjack_write", f"LJWrite_{suffix}"),
            ("opc_read", f"OPCRead_{suffix}"),
            ("opc_write", f"OPCWrite_{suffix}"),
        ]
        self._task_names.extend(name for _, name in task_pages)
        for page_type, page_name in project_pages:
            create(page_type, page_name)
            self._page_names.append(page_name)
        for page_type, page_name in task_pages:
            create(page_type, page_name)
        for _, page_name in project_pages + task_pages:
            self.console.layout.close_tab(page_name)

    def teardown(self) -> None:
        if not self._pages_deleted:
            self._cleanup_pages.extend(self._page_names)
        # Each task page saves its task to the Core on creation.
        with self._try_to("find created tasks"):
            if self._task_names:
                self.track_test_tasks(
                    self.client.tasks.retrieve(names=self._task_names)
                )
        super().teardown()
