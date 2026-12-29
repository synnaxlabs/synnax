#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy


class TestLogixControllerActions:
    def test_builds_a_set_action(self) -> None:
        """Should build a set action from the package exports."""
        action = sy.logix.controller.set(
            sy.logix.controller.SetPayload(path=["name"], value="Other PLC")
        )
        assert isinstance(action, sy.logix.controller.SetAction)
        assert action.set.path == ["name"]
        assert action.set.value == "Other PLC"

    def test_builds_a_set_of_the_whole_read_list(self) -> None:
        """Should build a set action that replaces every read binding."""
        action = sy.logix.controller.set(
            sy.logix.controller.SetPayload(path=["reads"], value=[])
        )
        assert action.set.path == ["reads"]
        assert action.set.value == []
