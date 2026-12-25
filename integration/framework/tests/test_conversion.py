#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from tests.arc.conversion import NARROW_CASES


class TestNarrowCases:
    def test_should_change_each_output_that_a_case_waits_on(self) -> None:
        """A wait reads the latest value of a channel, so an output that keeps the
        value of the case before passes before the new write lands."""
        last: dict[str, int] = {}
        stale: list[str] = []
        for case in NARROW_CASES:
            for channel, expected in case.expected.items():
                if last.get(channel) == expected:
                    stale.append(f"{case.input}={case.value}: {channel}")
            last.update(case.expected)
        assert stale == []
