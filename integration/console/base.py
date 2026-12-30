#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import time
from collections.abc import Callable

from playwright.sync_api import Page, TimeoutError as PlaywrightTimeoutError

from console.context_menu import ContextMenu
from console.layout import LayoutClient
from console.notifications import NotificationsClient
from console.tree import Tree

_POLL_MS = 100
_CORE_TIMEOUT_S = 5


class ResourceClient:
    """Shared wiring for resource helper clients.

    Exposes the one Page, ContextMenu, NotificationsClient, and Tree the
    injected LayoutClient owns, so every client shares the same instances.
    """

    layout: LayoutClient
    page: Page
    ctx_menu: ContextMenu
    notifications: NotificationsClient
    tree: Tree

    def __init__(self, layout: LayoutClient) -> None:
        self.layout = layout
        self.page = layout.page
        self.ctx_menu = layout.ctx_menu
        self.notifications = layout.notifications
        self.tree = layout.tree

    def _wait_for_one[T](
        self,
        retrieve: Callable[[], list[T]],
        check: Callable[[T], bool],
        message: str,
    ) -> T:
        """Wait until the Core returns exactly one record, and it passes check.

        :returns: The record.
        :raises PlaywrightTimeoutError: With message, if that does not happen in time.
        """
        deadline = time.monotonic() + _CORE_TIMEOUT_S
        while True:
            found = retrieve()
            if len(found) == 1 and check(found[0]):
                return found[0]
            if time.monotonic() >= deadline:
                raise PlaywrightTimeoutError(message)
            self.page.wait_for_timeout(_POLL_MS)

    def _wait_for_none[T](self, retrieve: Callable[[], list[T]], message: str) -> None:
        """Wait until the Core returns no record.

        :raises PlaywrightTimeoutError: With message, if that does not happen in time.
        """
        deadline = time.monotonic() + _CORE_TIMEOUT_S
        while retrieve():
            if time.monotonic() >= deadline:
                raise PlaywrightTimeoutError(message)
            self.page.wait_for_timeout(_POLL_MS)
