#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A scheduler trace of a Linux machine of the HITL station."""

import pathlib
from collections.abc import Callable

_INSTANCE = "/sys/kernel/tracing/instances/hitl"
_EVENTS = ("sched/sched_switch", "sched/sched_waking", "irq", "irq_vectors")
# Each CPU keeps its newest events. At 10 kHz, the CPU of the timer fills a few MB each
# second, and a late fire reaches the test in well under a second.
_BUFFER_KB = 8192
_SAVED_S = 2

# Removes the trace that an abandoned run left.
_REMOVE = f"if [ -d {_INSTANCE} ]; then rmdir {_INSTANCE}; fi"
# The clock of the trace and /proc/uptime both count from boot.
_START = "; ".join(
    [
        "set -e",
        _REMOVE,
        f"mkdir {_INSTANCE}",
        f"cd {_INSTANCE}",
        "echo 0 > tracing_on",
        "echo boot > trace_clock",
        f"echo {_BUFFER_KB} > buffer_size_kb",
        *(f"echo 1 > events/{event}/enable" for event in _EVENTS),
        "echo 1 > tracing_on",
    ]
)
_FREEZE = f"echo 0 > {_INSTANCE}/tracing_on && cat /proc/uptime"


class SchedTrace:
    """Records which thread runs on each CPU, what wakes it, and each interrupt, in a
    ring buffer of the kernel. After a late fire, freeze it, then save it."""

    def __init__(
        self,
        ssh: Callable[[str], str],
        fetch: Callable[[str, pathlib.Path], None],
    ) -> None:
        """
        :param ssh: Runs a shell command on the machine and returns its output. Its user
            runs sudo with no password.
        :param fetch: Copies a file, named from the home directory, from the machine.
        """
        self._ssh = ssh
        self._fetch = fetch
        self._frozen_at: float | None = None

    @property
    def frozen(self) -> bool:
        """Whether a freeze waits for its save."""
        return self._frozen_at is not None

    def start(self) -> None:
        """Records until freeze or stop."""
        self._sudo(_START)

    def freeze(self) -> None:
        """Stops the recording, so newer events do not replace the late fire."""
        self._frozen_at = float(self._sudo(_FREEZE).split()[0])

    def save(self, folder: pathlib.Path, name: str) -> pathlib.Path:
        """Writes the last seconds before the freeze to a gzipped text file in folder,
        and returns the path of the file. Records again, also when the save fails."""
        if self._frozen_at is None:
            raise RuntimeError("Freeze the trace before saving it")
        since = self._frozen_at - _SAVED_S
        # A line of the trace holds its time as seconds, then a colon.
        keep = (
            f"awk -v since={since:.2f} '/^#/ || (match($0, /[0-9]+[.][0-9]+: /) && "
            "substr($0, RSTART, RLENGTH - 2) + 0 >= since)'"
        )
        # A retry shares the folder, so the time keeps the file of each attempt.
        path = folder / f"sched-trace-{name}-{self._frozen_at:.0f}.txt.gz"
        try:
            self._ssh(f"sudo -n cat {_INSTANCE}/trace | {keep} | gzip > hitl/trace.gz")
            self._fetch("hitl/trace.gz", path)
        finally:
            self._frozen_at = None
            self._sudo(f"echo > {_INSTANCE}/trace && echo 1 > {_INSTANCE}/tracing_on")
        return path

    def stop(self) -> None:
        """Removes the ring buffer from the machine."""
        self._sudo(_REMOVE)

    def _sudo(self, command: str) -> str:
        return self._ssh(f"sudo -n sh -c '{command}'")
