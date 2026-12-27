#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The CPU use of the processes on the machine that runs a test."""

import time
from collections.abc import Callable, Mapping

import psutil

CPUTimes = Mapping[tuple[int, str], float]
"""The CPU seconds that each process has used, by its ID and name."""

MIN_CORES = 0.1
"""The least CPU use, in cores, that a report lists."""


def cpu_times() -> CPUTimes:
    """Returns the CPU times of the processes that the user may read."""
    times = {}
    for process in psutil.process_iter(["name", "cpu_times"]):
        # The idle process of Windows uses the time that no other process takes.
        if process.pid == 0 or process.info["cpu_times"] is None:
            continue
        used = process.info["cpu_times"]
        times[(process.pid, process.info["name"] or "?")] = used.user + used.system
    return times


class HostLoad:
    """Measures the CPU use of each process from its creation to report()."""

    def __init__(
        self,
        read: Callable[[], CPUTimes] = cpu_times,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._read = read
        self._clock = clock
        self._start = clock()
        self._before = read()

    def report(self) -> str:
        """Returns the processes that used MIN_CORES or more, the busiest first. It
        misses a process that ended before the call."""
        elapsed = self._clock() - self._start
        cores = {
            process: (used - self._before.get(process, 0)) / elapsed
            for process, used in self._read().items()
        }
        busy = sorted(
            (item for item in cores.items() if item[1] >= MIN_CORES),
            key=lambda item: item[1],
            reverse=True,
        )
        listed = ", ".join(f"{name} ({pid}) {n:.1f}" for (pid, name), n in busy)
        return f"The busy processes of the host (PID, cores): {listed or 'none'}."
