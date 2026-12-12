#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import TypedDict

from playwright.sync_api import (
    Locator,
    Page,
    TimeoutError as PlaywrightTimeoutError,
    expect,
)
from pydantic import TypeAdapter

import synnax as sy

# A notification expires on its own after a few seconds, so a button that is still
# attached resolves at once.
_SILENCE_TIMEOUT = 1000
_CLOSE_ALL_TIMEOUT = 5 * sy.TimeSpan.SECOND

_READ_JS = """(elements) => elements.map((el) => {
  const text = (selector) => el.querySelector(selector)?.innerText.trim() ?? "";
  return {
    message: text(".lyra-notification__message"),
    description: text(".lyra-notification__description"),
    color: el.querySelector(".lyra-notification__indicator")?.style.color ?? "",
  };
})"""

# The indicator carries its variant only as the color it paints with, set on its style.
_VARIANT_COLORS: dict[str, sy.status.Variant] = {
    "var(--pluto-error-z)": "error",
    "var(--pluto-warning-m1)": "warning",
    "var(--pluto-primary-z)": "success",
    "var(--pluto-text-disabled)": "disabled",
}


class _Toast(TypedDict):
    message: str
    description: str
    color: str


_TOASTS: TypeAdapter[list[_Toast]] = TypeAdapter(list[_Toast])


def click_past(target: Locator) -> None:
    """Click a target that toasts can cover.

    Toasts land at any time and stack over forms and toolbars, so the click skips the
    hit test. Focus moves first, as a real click does, so the field that had focus
    blurs and commits its value.

    :param target: The element to click. It must become enabled within 5 seconds.
    """
    expect(target).to_be_enabled(timeout=5000)
    target.focus()
    target.dispatch_event("click")


class NotificationsClient:
    """Notifications management for Console UI automation."""

    def __init__(self, page: Page):
        self.page = page

    def _all(self) -> Locator:
        """All visible notifications. Each notification carries role=status."""
        return self.page.get_by_role("status")

    def _read(self) -> object:
        return self._all().evaluate_all(_READ_JS)

    def check(
        self, *, timeout: sy.CrudeTimeSpan = 200 * sy.TimeSpan.MILLISECOND
    ) -> list[sy.Status]:
        """Check for notifications in the bottom right corner.

        Polls every 50ms until notifications are found or timeout is reached.

        :param timeout: Maximum time to wait for notifications.
        :returns: The notifications, each with its variant, message, and description.
        """
        timer = sy.Timer()
        timeout_span = sy.TimeSpan.from_seconds(timeout)
        poll_interval = 50 * sy.TimeSpan.MILLISECOND

        while timer.elapsed() < timeout_span:
            # One call reads every notification, so a toast that arrives mid-read cannot
            # shift the others.
            notifications = [
                sy.Status(
                    message=t["message"],
                    description=t["description"],
                    variant=_VARIANT_COLORS.get(t["color"], "info"),
                )
                for t in _TOASTS.validate_python(self._read())
            ]
            if len(notifications) > 0:
                return notifications
            sy.sleep(poll_interval)

        return []

    def close(self, *, notification_index: int = 0) -> bool:
        """Close a notification by clicking its Silence button.

        :param notification_index: Index of the notification to close (0 for
            first).
        :returns: True if the notification was closed, False if not found.
        """
        try:
            notifications = self._all()
            if notifications.count() <= notification_index:
                return False

            notification = notifications.nth(notification_index)
            close_button = notification.get_by_role(
                "button", name="Silence", exact=True
            )

            if close_button.count() > 0:
                close_button.first.dispatch_event("click")
                notification.wait_for(state="hidden", timeout=2000)
                return True
            return False

        except PlaywrightTimeoutError:
            return False

    def close_all(self) -> None:
        """Silence every notification, including the ones folded behind the "+N more"
        control, and wait for them to clear.

        A notification that expires on its own before its click lands is already in
        the wanted state, so it does not fail the call. A notification that arrives
        during the call is silenced too. Raises if notifications still show after
        five seconds.
        """
        buttons = self._all().get_by_role("button", name="Silence", exact=True)
        clear_all = self.page.locator(".console-notifications__controls").get_by_role(
            "button", name="Clear all", exact=True
        )
        timer = sy.Timer()
        while (count := buttons.count()) > 0:
            if timer.elapsed() >= _CLOSE_ALL_TIMEOUT:
                raise AssertionError(
                    f"{count} notifications still show after {_CLOSE_ALL_TIMEOUT}"
                )
            if clear_all.count() > 0:
                try:
                    clear_all.dispatch_event("click", timeout=_SILENCE_TIMEOUT)
                except PlaywrightTimeoutError:
                    # An expired toast can drop the count to four and hide the control.
                    pass
            # Last to first: a silenced toast unmounts and shifts the indexes after it.
            for i in reversed(range(buttons.count())):
                try:
                    buttons.nth(i).dispatch_event("click", timeout=_SILENCE_TIMEOUT)
                except PlaywrightTimeoutError:
                    pass

    def close_connection(self) -> bool:
        """Close the 'Connected to...' notification if present.

        :returns: True if the notification was found and close was triggered,
            False otherwise.
        """
        notification = self._all().filter(has_text="Connected to")
        if notification.count() == 0:
            return False

        close_btn = notification.first.get_by_role("button", name="Silence", exact=True)
        if close_btn.count() == 0:
            return False
        try:
            close_btn.first.dispatch_event("click", timeout=2000)
            return True
        except PlaywrightTimeoutError:
            return False

    def wait_for(
        self, text: str, *, name: str | None = None, description: str | None = None
    ) -> bool:
        """Wait for a notification containing specific text to appear.

        :param text: Text to search for in the notification.
        :param name: Text the notification's name must contain, if given.
        :param description: Text the notification's description must contain, if
            given.
        :returns: True if the notification was found, False if timeout.
        """
        notification = self._all().filter(has_text=text)
        if name is not None:
            notification = notification.filter(
                has=self.page.locator(".lyra-notification__name", has_text=name)
            )
        if description is not None:
            notification = notification.filter(
                has=self.page.locator(
                    ".lyra-notification__description", has_text=description
                )
            )
        try:
            notification.first.wait_for(state="visible", timeout=5000)
            return True
        except PlaywrightTimeoutError:
            return False
