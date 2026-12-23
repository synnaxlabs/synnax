#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os

from tests.hitl.host_load import CPUTimes, HostLoad, cpu_times


def _report(before: CPUTimes, after: CPUTimes) -> str:
    """Returns the report of a load measured over 10 seconds."""
    reads, times = iter([before, after]), iter([100.0, 110.0])
    return HostLoad(read=lambda: next(reads), clock=lambda: next(times)).report()


class TestHostLoad:
    def test_should_list_the_busiest_process_first(self) -> None:
        before = {(1, "sshd"): 500.0, (2, "vm"): 40.0}
        after = {(1, "sshd"): 510.0, (2, "vm"): 80.0}
        assert _report(before, after) == (
            "The busy processes of the host (PID, cores): vm (2) 4.0, sshd (1) 1.0."
        )

    def test_should_leave_out_a_process_that_uses_little(self) -> None:
        report = _report({(1, "sshd"): 500.0}, {(1, "sshd"): 500.5})
        assert report.endswith("(PID, cores): none.")

    def test_should_count_a_process_that_started_later(self) -> None:
        assert "new (3) 0.5" in _report({}, {(3, "new"): 5.0})

    def test_should_read_the_processes_of_this_machine(self) -> None:
        assert os.getpid() in {pid for pid, _ in cpu_times()}
