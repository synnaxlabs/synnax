#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.notifications import NotificationsClient


class FakeToastsClient(NotificationsClient):
    def __init__(self, color: str = "var(--pluto-error-z)") -> None:
        """Holds no page: the fake read never reaches one.

        :param color: The color on the style of the toast's indicator, as Lyra sets it.
        """
        self.color = color

    def _read(self) -> object:
        return [{"color": self.color, "message": "Failed", "description": "No Core"}]


class TestCheck:
    def test_should_return_each_notification_as_a_status(self) -> None:
        status = FakeToastsClient().check()[0]
        assert isinstance(status, sy.Status)
        assert status.variant == "error"
        assert status.message == "Failed"
        assert status.description == "No Core"

    def test_should_read_the_variant_from_the_indicator_color(self) -> None:
        assert FakeToastsClient("var(--pluto-warning-m1)").check()[0].variant == (
            "warning"
        )
        assert FakeToastsClient("var(--pluto-primary-z)").check()[0].variant == (
            "success"
        )

    def test_should_read_an_indicator_without_a_variant_color_as_info(self) -> None:
        assert FakeToastsClient("var(--pluto-text-color)").check()[0].variant == "info"
