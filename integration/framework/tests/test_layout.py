#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.layout import LayoutClient
from console.notifications import NotificationsClient


class FakeNotifications(NotificationsClient):
    def __init__(self, messages: list[str]) -> None:
        """Holds no page: check and close only touch the list of messages."""
        self.messages = messages

    def check(self, *, timeout: sy.CrudeTimeSpan = 0) -> list[sy.Status]:
        return [sy.Status(message=m, variant="error") for m in self.messages]

    def close(self, *, notification_index: int = 0) -> bool:
        del self.messages[notification_index]
        return True


class FakeLayout(LayoutClient):
    def __init__(self, messages: list[str]) -> None:
        self.notifications = FakeNotifications(messages)


class TestCheckForErrors:
    def test_should_close_the_matching_notification(self) -> None:
        messages = ["Connected to Core", "Failed to register user"]
        assert FakeLayout(messages).check_for_errors("user")
        assert messages == ["Connected to Core"]

    def test_should_return_false_when_nothing_matches(self) -> None:
        messages = ["Connected to Core"]
        assert not FakeLayout(messages).check_for_errors("user")
        assert messages == ["Connected to Core"]
