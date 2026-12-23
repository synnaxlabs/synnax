#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

from tests.driver.outage_case import lost_spooled

PREFIX = "W1223 03:07:01.159978   32156 rack.cpp:526] "


class TestLostSpooled:
    @pytest.mark.parametrize(
        "report",
        [
            "Dropped spooled frames. The Core refused 100 spooled frames, most often "
            "because it had stored data at their times.",
            "Set aside 2 spool segments. The Driver kept the segments that failed "
            "their checks in /spool: 1.seg: Bad checksum.",
        ],
    )
    def test_lost(self, report: str) -> None:
        """Should return each line that reports a loss, and no other line."""
        line = PREFIX + report
        log = f"{PREFIX}started successfully\n{line}\n{PREFIX}stopped\n"
        assert lost_spooled(log.encode()) == [line]

    def test_none(self) -> None:
        """Should not take a refused frame that the Core holds as a loss."""
        log = (
            "[spool.drainer] the Core refused a frame of counter: "
            "[sy.validation.overlap] writer starts inside its stored data\n"
            "[spool.drainer] retry 1 in 1 s: no space left on device\n"
        )
        assert lost_spooled(log.encode()) == []
