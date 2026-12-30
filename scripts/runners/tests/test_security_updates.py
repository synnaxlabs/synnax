#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import os
import signal
import subprocess
import urllib.request
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest

import security_updates
from security_updates import INTERVAL, due, identity, install, main, pending, report

ME = {"region": "us-east-2", "instanceId": "i-0f44"}
NOW = datetime(2026, 12, 30, tzinfo=UTC)
# Ends at a SIGTERM after it logs that the package in progress is done.
SLOW = "trap 'echo finished >> \"$CALLS\"; exit 0' TERM\nwhile :; do sleep 0.02; done"


class Host:
    """A PATH whose package tools log each call, and run a script when one is set."""

    def __init__(self, path: Path) -> None:
        self.bin = path / "bin"
        self.bin.mkdir()
        self.log = path / "calls"
        for name in ("dpkg", "apt-get", "unattended-upgrade"):
            self.set(name)

    def set(self, name: str, body: str = "") -> Path:
        tool = self.bin / name
        tool.write_text(f'#!/bin/bash\necho "{name} $*" >> "$CALLS"\n{body}\n')
        tool.chmod(0o755)
        return tool

    @property
    def calls(self) -> list[str]:
        return self.log.read_text().splitlines() if self.log.exists() else []


@pytest.fixture
def host(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Host:
    h = Host(tmp_path)
    monkeypatch.setenv("PATH", f"{h.bin}:{os.environ['PATH']}")
    monkeypatch.setenv("CALLS", str(h.log))
    return h


class SSM:
    def __init__(self) -> None:
        self.region = ""
        self.items: list[dict[str, Any]] = []

    def connect(self, region: str) -> "SSM":
        self.region = region
        return self

    def put_compliance_items(self, **kwargs: Any) -> None:
        self.items.append(kwargs)


class TestDue:
    def test_should_be_due_with_no_earlier_run(self, tmp_path: Path) -> None:
        assert due(tmp_path / "stamp", now=0)

    def test_should_be_due_again_after_the_interval(self, tmp_path: Path) -> None:
        stamp = tmp_path / "stamp"
        stamp.touch()
        os.utime(stamp, (1000, 1000))
        assert not due(stamp, now=1000 + INTERVAL - 1)
        assert due(stamp, now=1000 + INTERVAL)


class TestInstall:
    def test_should_repair_dpkg_and_read_the_lists_before_the_upgrade(
        self, host: Host
    ) -> None:
        assert install(budget=30)
        assert host.calls == [
            "dpkg --force-confdef --force-confold --configure -a",
            "apt-get update -qq",
            "unattended-upgrade ",
        ]

    def test_should_let_the_package_in_progress_finish_at_the_end_of_the_budget(
        self, host: Host
    ) -> None:
        host.set("unattended-upgrade", SLOW)
        assert not install(budget=1)
        assert host.calls[-1] == "finished"

    def test_should_let_the_package_in_progress_finish_when_the_machine_stops(
        self, host: Host
    ) -> None:
        host.set(
            "unattended-upgrade",
            f"{SLOW.splitlines()[0]}\nkill -TERM $PPID\n{SLOW.splitlines()[1]}",
        )
        before = signal.getsignal(signal.SIGTERM)
        assert not install(budget=30)
        assert host.calls[-1] == "finished"
        assert signal.getsignal(signal.SIGTERM) == before

    def test_should_report_an_upgrade_that_fails(self, host: Host) -> None:
        host.set("unattended-upgrade", "exit 1")
        assert not install(budget=30)

    @pytest.mark.parametrize("body", ["exit 100", "exec sleep 30"])
    def test_should_not_upgrade_without_new_package_lists(
        self, host: Host, body: str
    ) -> None:
        host.set("apt-get", body)
        assert not install(budget=0.5)
        assert host.calls[-1] == "apt-get update -qq"


class TestPending:
    def test_should_count_only_the_security_updates(self, host: Host) -> None:
        tool = host.set("apt-check", "printf '12;5' >&2")
        assert pending(str(tool)) == 5

    def test_should_fail_when_the_count_fails(self, host: Host) -> None:
        tool = host.set("apt-check", "exit 1")
        with pytest.raises(subprocess.CalledProcessError):
            pending(str(tool))


class TestIdentity:
    def test_should_read_the_document_with_a_token(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        def urlopen(request: urllib.request.Request, *, timeout: float) -> io.BytesIO:
            if request.get_method() == "PUT":
                return io.BytesIO(b"token")
            assert request.headers["X-aws-ec2-metadata-token"] == "token"
            return io.BytesIO(json.dumps(ME).encode())

        monkeypatch.setattr(urllib.request, "urlopen", urlopen)
        assert identity() == ME


class TestReport:
    @pytest.mark.parametrize(
        ("count", "status"), [(0, "COMPLIANT"), (3, "NON_COMPLIANT")]
    )
    def test_should_replace_the_report_of_the_instance(
        self, count: int, status: str
    ) -> None:
        ssm = SSM()
        report(ssm, instance="i-0f44", count=count, now=NOW)
        assert ssm.items[0]["ResourceId"] == "i-0f44"
        assert ssm.items[0]["ExecutionSummary"] == {"ExecutionTime": NOW}
        assert ssm.items[0]["Items"][0]["Status"] == status
        assert ssm.items[0]["Items"][0]["Details"] == {"Count": str(count)}

    def test_should_match_the_aws_api(self, monkeypatch: pytest.MonkeyPatch) -> None:
        """botocore checks the arguments against the API model before it sends them."""
        monkeypatch.setenv("AWS_ACCESS_KEY_ID", "test")
        monkeypatch.setenv("AWS_SECRET_ACCESS_KEY", "test")
        ssm: Any = security_updates.client("us-east-2")
        sent: list[dict] = []

        def answer(params: dict, **_: object) -> tuple[object, dict]:
            sent.append(params)
            return type("Response", (), {"status_code": 200})(), {}

        ssm.meta.events.register("before-call.ssm.PutComplianceItems", answer)
        report(ssm, instance="i-0f44", count=1, now=NOW)
        assert len(sent) == 1


class TestMain:
    def test_should_install_then_report_what_is_left(
        self, host: Host, tmp_path: Path
    ) -> None:
        ssm, stamp = SSM(), tmp_path / "stamp"
        args: dict[str, Any] = {
            "stamp": stamp,
            "budget": 30,
            "count": lambda: 2,
            "whoami": lambda: ME,
            "connect": ssm.connect,
        }
        assert main(**args) == 0
        assert ssm.region == "us-east-2"
        assert ssm.items[0]["ResourceId"] == "i-0f44"
        assert stamp.exists()
        calls = len(host.calls)
        assert main(**args) == 0
        assert len(host.calls) == calls
        assert len(ssm.items) == 1

    def test_should_go_on_at_the_next_boot_after_a_run_that_was_cut_short(
        self, host: Host, tmp_path: Path
    ) -> None:
        host.set("unattended-upgrade", SLOW)
        ssm, stamp = SSM(), tmp_path / "stamp"
        main(
            stamp=stamp,
            budget=1,
            count=lambda: 9,
            whoami=lambda: ME,
            connect=ssm.connect,
        )
        assert not stamp.exists()
        assert ssm.items[0]["Items"][0]["Status"] == "NON_COMPLIANT"
