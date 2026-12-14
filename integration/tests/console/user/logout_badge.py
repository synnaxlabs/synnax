#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""Test logging out via user badge dropdown."""

from tests.console.user.login_logout import UserLoginLogout


class UserLogoutBadge(UserLoginLogout):
    """Test logging out via the user badge dropdown menu."""

    user_name = "BadgeTest User"

    def log_out(self) -> None:
        self.console.access.log_out_via_badge()
