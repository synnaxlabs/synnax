#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

from playwright.sync_api import Locator, Page, TimeoutError as PlaywrightTimeoutError

import synnax as sy
from console.access import AccessClient
from console.arc import ArcClient
from console.channels import ChannelClient
from console.cluster import ClusterClient
from console.devices import DevicesClient
from console.docs import DocsClient
from console.enumerations import EnumerationClient
from console.labels import LabelClient
from console.layout import LayoutClient
from console.notifications import NotificationsClient
from console.pages import PagesClient
from console.panels import PanelsClient
from console.project import ProjectClient
from console.range import Client as RangesClient
from console.secrets import CertificateClient, SecretClient
from console.statuses import StatusesClient
from console.tasks import TaskClient


class Console:
    """
    Console UI automation interface - thin orchestration layer.

    Composes specialized clients for interacting with the Synnax Console application.
    Layout operations are accessed through self.layout (LayoutClient). Each client
    imports and instantiates its own utilities (notifications, ctx_menu, tree).
    """

    access: AccessClient
    arc: ArcClient
    channels: ChannelClient
    client: sy.Synnax
    cluster: ClusterClient
    docs: DocsClient
    enumerations: EnumerationClient
    labels: LabelClient
    certificates: CertificateClient
    layout: LayoutClient
    notifications: NotificationsClient
    devices: DevicesClient
    ranges: RangesClient
    secrets: SecretClient
    statuses: StatusesClient
    tasks: TaskClient
    project: ProjectClient
    pages: PagesClient
    panels: PanelsClient
    page: Page

    def __init__(self, *, page: Page, client: sy.Synnax, results_dir: Path):
        self.page = page
        self.client = client
        self.layout = LayoutClient(page=page, results_dir=results_dir)
        self.notifications = self.layout.notifications
        self.docs = DocsClient(self.layout)
        self.labels = LabelClient(layout=self.layout, client=self.client)
        self.enumerations = EnumerationClient(layout=self.layout, client=self.client)
        self.secrets = SecretClient(self.layout)
        self.certificates = CertificateClient(self.layout)
        self.devices = DevicesClient(layout=self.layout, client=self.client)
        self.arc = ArcClient(self.layout)
        self.access = AccessClient(self.layout)
        self.channels = ChannelClient(layout=self.layout, client=self.client)
        self.cluster = ClusterClient(self.layout)
        self.project = ProjectClient(self.layout)
        self.pages = PagesClient(
            layout=self.layout, client=self.client, project=self.project
        )
        self.panels = PanelsClient(self.layout)
        self.ranges = RangesClient(self.layout)
        self.statuses = StatusesClient(self.layout)
        self.tasks = TaskClient(self.layout)

    def check_for_error_screen(self) -> None:
        """Checks for 'Something went wrong' text and clicks 'Try again' if found"""
        sy.sleep(0.3)
        if self.page.get_by_text("Something went wrong").is_visible():
            sy.sleep(0.2)
            self.page.get_by_text("Try again").click()
            sy.sleep(0.2)

    def screenshot(self, name: str | None = None) -> None:
        """Take a screenshot of the entire console page."""
        if name is None:
            name = "console.png"
        elif not name.endswith(".png"):
            name = name + ".png"

        self.page.screenshot(
            path=str(self.layout.results_dir / name),
            full_page=True,
            animations="disabled",
            type="png",
        )

    def reload(self, *, saved: bool = False) -> None:
        """Reload the console page.

        :param saved: Reload through the Reload Console item of the window menu, which
            saves the session first. A page reload loses the session changes of the
            last moments, since the session saves after a short pause.
        """
        if not saved:
            self.page.reload()
        else:
            width = (self.page.viewport_size or {"width": 1280})["width"]
            with self.page.expect_navigation(timeout=30000):
                self.layout.ctx_menu.open_at(width / 2, 12).click_option(
                    "Reload Console"
                )
        self.page.wait_for_load_state("load", timeout=30000)
        self.page.wait_for_selector(
            ".console-palette button", state="visible", timeout=30000
        )

    def _dismiss_unsaved_changes_dialog(self) -> None:
        """Dismiss the 'Lose Unsaved Changes' dialog if present."""
        if self.page.get_by_text("Lose Unsaved Changes").count() > 0:
            self.page.get_by_role("button", name="Confirm").click()

    def _find_tab_to_close(self, except_tabs: list[str]) -> Locator | None:
        """Find the first tab that should be closed.

        Skips tabs that become stale during iteration (can happen if DOM updates).
        """
        for tab in self.page.locator(LayoutClient.TAB_SELECTOR).all():
            try:
                name = tab.inner_text(timeout=5000).strip()
            except PlaywrightTimeoutError:
                continue  # Tab became stale, skip it
            if name not in except_tabs:
                return tab
        return None

    def close_all_tabs(self, *, except_tabs: list[str] | None = None) -> None:
        """Close all tabs except specified ones.

        :param except_tabs: Tab names to keep open. Defaults to ["Get Started"].
        :raises RuntimeError: If tabs remain open after max iterations.
        """
        if except_tabs is None:
            except_tabs = ["Get Started"]

        self.layout.close_left_toolbar()

        tabs_to_close = [
            tab
            for tab in self.page.locator(LayoutClient.TAB_SELECTOR).all()
            if tab.inner_text(timeout=5000).strip() not in except_tabs
        ]

        for _ in range(len(tabs_to_close)):
            tab = self._find_tab_to_close(except_tabs)
            if tab is None:
                return
            # The close button reveals on tab hover; the tab icon covers it until
            # then.
            tab.hover()
            tab.get_by_label("Close", exact=True).click()
            self._dismiss_unsaved_changes_dialog()
