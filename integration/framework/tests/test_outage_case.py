#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import sys
from pathlib import Path
from typing import NoReturn

import pytest

from framework import drivers
from framework.models import SynnaxConnection
from tests.driver.outage_case import OutageCase, lost_spooled

PREFIX = "W1223 03:07:01.159978   32156 rack.cpp:526] "
LOSS = "Dropped spooled frames. The Core refused 1 spooled frames."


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


class _Case(OutageCase):
    """A case with no conductor, so a failure only raises."""

    def run(self) -> None: ...

    def fail(self, message: str | None = None) -> NoReturn:
        raise RuntimeError(message)


@pytest.mark.skipif(sys.platform == "win32", reason="the fake Driver is a POSIX script")
class TestCheckSpoolDelivered:
    @staticmethod
    def case(tmp_path: Path, script: str, stop_timeout: float = 15) -> OutageCase:
        """Returns a case whose Driver is a shell script."""
        binary = tmp_path / "synnax-driver"
        binary.write_text(f"#!/bin/sh\n{script}\n")
        binary.chmod(0o755)
        case = _Case.__new__(_Case)
        case._driver = drivers.Process(
            binary=binary,
            connection=SynnaxConnection(port=9300, username="admin", password="pw"),
            log_path=tmp_path / "driver.log",
            stop_timeout=stop_timeout,
        )
        return case

    @pytest.mark.parametrize(
        ("script", "failure"),
        [
            ("exit 3", "exited with code 3"),
            ("read line; exit 3", "exited with code 3"),
            # SIGABRT would make the exit wait for the core dump handler of the host.
            ("read line; kill -KILL $$", "exited with code -9"),
            (f"read line; echo '{LOSS}'", "reported spooled frames as lost"),
        ],
        ids=["crashed", "failed at stop", "killed at stop", "lost"],
    )
    def test_fails(self, tmp_path: Path, script: str, failure: str) -> None:
        """Should fail on a crash, a signal, or a reported loss."""
        with pytest.raises(RuntimeError, match=failure):
            self.case(tmp_path, script).check_spool_delivered()

    def test_hung(self, tmp_path: Path) -> None:
        """Should fail when the Driver does not exit in time."""
        case = self.case(tmp_path, "exec sleep 60", stop_timeout=0.2)
        with pytest.raises(RuntimeError, match="did not stop in time"):
            case.check_spool_delivered()

    def test_passes(self, tmp_path: Path) -> None:
        """Should accept a clean stop with no loss."""
        self.case(tmp_path, "read line; echo stopped").check_spool_delivered()

    def test_last(self, tmp_path: Path) -> None:
        """Should judge only the Driver that ran last."""
        case = self.case(tmp_path, f"read line; echo '{LOSS}'; exit 3")
        assert case._driver is not None
        clean = tmp_path / "synnax-driver-next"
        clean.write_text("#!/bin/sh\nread line\n")
        clean.chmod(0o755)
        assert case._driver.restart(clean)
        case.check_spool_delivered()
