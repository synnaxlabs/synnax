#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from typing import Unpack
from urllib.request import urlopen
from uuid import uuid4

from playwright.sync_api import (
    Browser,
    BrowserContext,
    BrowserType,
    Page,
    Playwright,
    sync_playwright,
)

import synnax as sy
from console.console import Console
from framework import resources
from framework.models import STATUS
from framework.proxy import SeverableProxy
from framework.test_case import Config, TestCase, param
from synnax import enumeration


class ConsoleCase(TestCase):
    """
    Console TestCase implementation using Playwright

    Per-case ``headed`` and ``slow_mo`` parameters override the ``--headed`` and
    ``--slow-mo`` conductor options.
    """

    playwright: Playwright | None
    browser: Browser
    page: Page
    headed: bool
    console: Console
    proxied: bool = False
    """Connect each Console to the Core through a proxy of its own, in ``proxies``. A
    ``round_trip_ms`` parameter adds the proxies too, and delays each by that much once
    its Console is ready."""

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.BROWSER}

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self.playwright = None
        # One context for each open Console, the test's own first.
        self._contexts: list[BrowserContext] = []
        # One proxy for each open Console, in the same order, when the case is proxied.
        self.proxies: list[SeverableProxy] = []
        self._cleanup_pages: list[str] = []
        self._project: sy.Project | None = None
        self._cleanup_enumerations: list[enumeration.Key] = []

    def execute(self) -> None:
        # Teardown errors are logged, not raised, so a subclass cleanup that raises
        # before super().teardown() would otherwise lose the trace and leave the driver
        # running.
        try:
            super().execute()
        finally:
            self._stop_tracing()
            self._close_browser()

    def setup(self) -> None:
        self._launch_browser()
        self._goto_console()
        self._log_in()
        self._bootstrap_project()
        self._delay_newest_link()

    def _launch_browser(self) -> None:
        headed = param(self.params, "headed", self.options.headed)
        slow_mo = param(self.params, "slow_mo", self.options.slow_mo)

        self.log(f"Opening browser in {'headed' if headed else 'headless'} mode")
        self.playwright = sync_playwright().start()
        browser_engine = self.determine_browser(self.playwright)
        # Playwright cannot drive the File System Access save picker, so remove the
        # local pickers; exports then fall back to plain downloads, which
        # expect_download captures. Inputs (expect_file_chooser) are unaffected.
        launch_args = (
            ["--disable-blink-features=FileSystemAccessLocal"]
            if browser_engine.name == "chromium"
            else []
        )
        self.browser = browser_engine.launch(
            headless=not headed, slow_mo=slow_mo, args=launch_args
        )
        self.page = self._open_page()

    def _open_page(self) -> Page:
        """Open a page in a context of its own, which shares no login or session state
        with the other pages, and start its trace."""
        context = self.browser.new_context(
            permissions=["clipboard-read", "clipboard-write"],
        )
        self._contexts.append(context)

        # Tracing is started immediately so that a partial trace is captured even
        # if setup itself fails. The trace is discarded on pass and persisted to
        # the results directory on FAILED / TIMEOUT / KILLED outcomes.
        context.tracing.start(
            name=self.name,
            screenshots=True,
            snapshots=True,
            sources=True,
        )

        page = context.new_page()
        page.set_default_timeout(param(self.params, "default_timeout", 15000))
        page.set_default_navigation_timeout(
            param(self.params, "default_nav_timeout", 15000)
        )
        return page

    def _goto_console(self, host: str | None = None, port: int | None = None) -> None:
        """Navigate to the Console, falling back to the dev server when the
        Core lacks an embedded Console. ``host`` and ``port`` default to the
        Core's."""
        self.console = self._load_console(self.page, host=host, port=port)

    def _load_console(
        self, page: Page, *, host: str | None = None, port: int | None = None
    ) -> Console:
        host = host or self.synnax_connection.server_address
        port = port or self.synnax_connection.port
        if self.proxied or self._round_trip_ms > 0:
            # A browser Console talks only to the address that served it, so the page
            # loads through the proxy too.
            proxy = SeverableProxy(target_host=host, target_port=port)
            self.proxies.append(proxy)
            host, port = proxy.listen_host, proxy.port

        # A plain request finds the Console's port without a page load in the browser.
        with urlopen(f"http://{host}:{port}/", timeout=5) as res:
            if b"core built without embedded console" in res.read().lower():
                # The dev Console connects to the Core whose port this key holds.
                page.add_init_script(
                    f"localStorage.setItem('synnax-dev-connection-port', '{port}')"
                )
                port = 5173
        page.goto(f"http://{host}:{port}/", timeout=20000)

        self.log(f"Console found on port {port}")
        return Console(page=page, client=self.client, results_dir=self.results_dir)

    @property
    def _round_trip_ms(self) -> int:
        return param(self.params, "round_trip_ms", 0)

    def _delay_newest_link(self) -> None:
        """Delay the link of the Console that opened last. A page load at 300 ms takes
        over 8 s, so each Console loads and logs in before its delay starts."""
        if self._round_trip_ms > 0:
            self.proxies[-1].delay(self._round_trip_ms * sy.TimeSpan.MILLISECOND)

    def _log_in(self, page: Page | None = None) -> None:
        page = page or self.page
        username = self.synnax_connection.username
        password = self.synnax_connection.password

        page.get_by_label("Username", exact=True).wait_for(
            state="visible", timeout=5000
        )
        username_input = page.get_by_label("Username", exact=True).first
        username_input.fill(username)

        password_input = page.get_by_label("Password", exact=True).first
        password_input.fill(password)

        page.get_by_role("button", name="Log in").click(timeout=2000)

    def _bootstrap_project(self) -> None:
        # Each test runs in its own project so tests never inherit one another's open
        # tabs (a project's panels persist server-side). The project is provisioned
        # through the client rather than the UI: create/delete are then fast and
        # independent of the browser's auth state (user tests log out or drop
        # permissions, which would hang a UI-driven teardown).
        #
        # The name is a random token, not the test name: the active project is shown in
        # the nav selector, so a name containing a UI word (e.g. a "...role..." test)
        # would be matched by page-wide text locators like click_btn("Role"). The test
        # name is logged for correlation.
        project_name = f"TestSpace-{uuid4().hex[:10]}"
        self.log(f"Test project: {project_name}")
        self._project = self.client.projects.create(name=project_name)
        self.console.access.bootstrap_project = project_name
        self.console.project.select_bootstrap(self._project.name)

        # Panels belong to the project, so a fresh project has none and the mosaic
        # does not render until one exists.
        self.console.layout.create_panel()

        self.console.close_all_tabs()
        self.console.notifications.close_connection()

    def open_console(self) -> Console:
        """Open one more Console on the test's project, as a second person would. It
        logs in on its own and shows the panel that the first Console shows.

        :returns: The new Console, which closes with the test.
        """
        if self._project is None:
            raise RuntimeError("setup() makes the project that a new Console opens")
        page = self._open_page()
        console = self._load_console(page)
        self._log_in(page)
        console.access.bootstrap_project = self._project.name
        console.project.select_bootstrap(self._project.name)
        console.notifications.close_connection()
        self._delay_newest_link()
        return console

    def teardown(self) -> None:
        # The cleanup below drives the browser, which hangs on a stalled link.
        for proxy in self.proxies:
            proxy.resume()
            proxy.delay(0)
        if self._cleanup_pages:
            try:
                self.console.pages.delete_many(self._cleanup_pages)
            except Exception as e:
                self.log(f"Failed to delete pages {self._cleanup_pages}: {e}")
        project = self._project
        if project is not None:
            try:
                self.client.projects.delete(project.key)
            except Exception as e:
                self.log(f"Failed to delete project {project.name}: {e}")
        # The Core refuses to delete an enumeration that a schematic uses, so the pages
        # and the project go first.
        if self._cleanup_enumerations:
            try:
                self.client.enumerations.delete(self._cleanup_enumerations)
            except Exception as e:
                self.log(f"Failed to delete enumerations: {e}")
        super().teardown()

    def create_enumeration(
        self, name: str, entries: list[str]
    ) -> enumeration.Enumeration:
        """Creates an enumeration with one entry for each name, of values 1, 2, and on,
        and deletes it in teardown."""
        created = self.client.enumerations.create(
            name=name,
            entries=[
                enumeration.Entry(key=entry.lower(), name=entry, value=i)
                for i, entry in enumerate(entries, start=1)
            ],
        )
        self._cleanup_enumerations.append(created.key)
        return created

    def _close_browser(self) -> None:
        # Stopping the driver also closes every browser it launched.
        if self.playwright is not None:
            self.playwright.stop()
        for proxy in self.proxies:
            proxy.close()

    def _stop_tracing(self) -> None:
        failed = self._status in (STATUS.FAILED, STATUS.TIMEOUT, STATUS.KILLED)
        for i, context in enumerate(self._contexts, start=1):
            try:
                if failed:
                    name = "trace.zip" if i == 1 else f"trace_console_{i}.zip"
                    trace_path = str(self.results_dir / name)
                    context.tracing.stop(path=trace_path)
                    self.log(f"Trace saved: {trace_path}")
                else:
                    context.tracing.stop()
            except Exception as e:
                # Tracing teardown must never break test teardown. The trace is a
                # debugging aid, not a correctness requirement.
                self.log(f"Failed to stop trace: {e}")

    def determine_browser(self, playwright: Playwright) -> BrowserType:
        """
        Provide random coverage for all browsers.
        """

        # SY-2928
        # Firefox failing in CI only
        # Webkit failing on Win in CI
        browsers = [playwright.chromium]
        selected = random.choice(browsers)
        self.log(f"Randomly selected browser: {selected.name}")
        return selected
