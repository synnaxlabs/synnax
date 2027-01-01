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
import re
import shutil
import signal
import socket
import subprocess
import tempfile
import threading
import time
import urllib.request
from collections.abc import Callable, Iterator
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest

import security_updates
from security_updates import (
    CLEAN_UP,
    GROUP,
    INTERVAL,
    READY_AT,
    RETRY,
    STOP_AT,
    Updates,
    available,
    due,
    identity,
    main,
    notify_ready,
    pending,
    postpone,
    report,
    socket_address,
)

ME = {"region": "us-east-2", "instanceId": "i-0f44"}
NOW = datetime(2026, 12, 30, tzinfo=UTC)
# Reports that it runs, then ends at a SIGTERM once the package in progress is done.
UPGRADE = """trap 'echo finished >> "$CALLS"; kill $!; exit 0' TERM
sleep 30 &
echo > "$RUNS"
wait"""
# Reports that it runs, then finishes its work once the spec lets it.
CONFIGURE = """echo > "$RUNS"
read -r < "$GO"
echo configured >> "$CALLS"
"""
DPKG = "dpkg --force-confdef --force-confold --configure -a"
UPDATE = "apt-get update -qq"
LIST = f"apt-get upgrade -s -qq --with-new-pkgs {security_updates.SECURITY}"
DOWNLOAD = f"{' '.join(security_updates.INSTALL)} --download-only"
INSTALL = f"{' '.join(security_updates.INSTALL)} --no-download"
FIX = "--fix-broken"
# An apt-get with a backlog. An install takes its packages off the list.
BACKLOG = """case "$1 $*" in
upgrade*) while read -r name; do
  echo "Inst $name [1] (2 Ubuntu:24.04/noble-security [amd64])"
done < "$LEFT" ;;
*--download-only*) ;;
install*) left=$(while read -r name; do
  [[ " $* " == *" $name "* ]] || echo "$name"
done < "$LEFT")
echo "$left" > "$LEFT" ;;
esac"""


class Host:
    """A PATH whose package tools log each call, and run a script when one is set. The
    pipes runs and go order a script and a spec without a clock."""

    def __init__(self, path: Path) -> None:
        self.bin = path / "bin"
        self.bin.mkdir()
        sleep = shutil.which("sleep")
        assert sleep is not None
        (self.bin / "sleep").symlink_to(sleep)
        self.log = path / "calls"
        self.runs = path / "runs"
        self.go = path / "go"
        self.left = path / "left"
        os.mkfifo(self.runs)
        os.mkfifo(self.go)
        for name in ("dpkg", "apt-get", "unattended-upgrade"):
            self.set(name)

    def set(self, name: str, body: str = "") -> Path:
        tool = self.bin / name
        tool.write_text(f'#!/bin/bash\necho "{name} $*" >> "$CALLS"\n{body}\n')
        tool.chmod(0o755)
        return tool

    def backlog(self, *names: str, body: str = "") -> None:
        """Gives apt-get these security updates to install."""
        self.left.write_text("".join(f"{name}\n" for name in names))
        self.set("apt-get", f"{body}\n{BACKLOG}")

    @property
    def groups(self) -> list[list[str]]:
        """The packages of each install."""
        return [
            call.removeprefix(INSTALL).split()
            for call in self.calls
            if call.startswith(INSTALL)
        ]

    def wait_until_runs(self) -> None:
        self.runs.read_text()

    def let_go(self) -> None:
        self.go.write_text("\n")

    @property
    def calls(self) -> list[str]:
        if not self.log.exists():
            return []
        return [c.strip() for c in self.log.read_text().splitlines()]


@pytest.fixture
def host(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Host]:
    h = Host(tmp_path)
    # Nothing else is on the PATH, so no spec can run the package tools of the machine.
    monkeypatch.setenv("PATH", str(h.bin))
    monkeypatch.setenv("CALLS", str(h.log))
    monkeypatch.setenv("RUNS", str(h.runs))
    monkeypatch.setenv("GO", str(h.go))
    monkeypatch.setenv("LEFT", str(h.left))
    # A SIGTERM that main does not handle fails the spec, not the test process.
    before = signal.signal(signal.SIGTERM, lambda *_: pytest.fail("no handler"))
    yield h
    signal.signal(signal.SIGTERM, before)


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

    def test_should_be_due_from_the_time_it_was_postponed_to(
        self, tmp_path: Path
    ) -> None:
        stamp = tmp_path / "stamp"
        postpone(stamp, until=1000)
        assert not due(stamp, now=999)
        assert due(stamp, now=1000)


class TestNotifyReady:
    def test_should_send_ready_to_the_socket(self) -> None:
        # The path of a socket is short, and tmp_path can be too long.
        with (
            tempfile.TemporaryDirectory(dir="/tmp") as directory,
            socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM) as s,
        ):
            address = f"{directory}/notify"
            s.bind(address)
            notify_ready(address)
            assert s.recv(64) == b"READY=1"

    def test_should_address_an_abstract_socket(self) -> None:
        assert socket_address("@notify") == "\0notify"


class TestUpdates:
    def test_should_read_the_lists_before_the_upgrade(self, host: Host) -> None:
        assert Updates(lambda: CLEAN_UP).install()
        assert host.calls == [UPDATE, LIST, LIST, "unattended-upgrade"]

    def test_should_install_the_backlog_in_groups(self, host: Host) -> None:
        names = [f"lib{i}" for i in range(GROUP + 5)]
        host.backlog(*names)
        assert Updates(lambda: CLEAN_UP).install()
        assert host.groups == [names[:GROUP], names[GROUP:]]
        assert host.calls[2:4] == [
            f"{DOWNLOAD} {' '.join(names[:GROUP])}",
            f"{INSTALL} {' '.join(names[:GROUP])}",
        ]
        assert host.calls[-1] == "unattended-upgrade"

    def test_should_keep_the_groups_of_a_run_that_was_cut_short(
        self, host: Host
    ) -> None:
        names = [f"lib{i}" for i in range(GROUP + 5)]
        host.backlog(*names)
        # The time is over once the first group is installed.
        assert not Updates(lambda: 0 if host.groups else 30).install()
        assert host.groups == [names[:GROUP]]
        assert "unattended-upgrade" not in host.calls
        assert Updates(lambda: CLEAN_UP).install()
        assert host.groups[1:] == [names[GROUP:]]

    def test_should_not_clean_up_when_it_may_run_into_a_job(self, host: Host) -> None:
        assert not Updates(lambda: CLEAN_UP - 1).install()
        assert host.calls == [UPDATE, LIST]

    def test_should_not_end_a_group_that_a_stop_meets(self, host: Host) -> None:
        def machine() -> None:
            host.wait_until_runs()
            updates.stop()
            host.let_go()

        host.backlog(
            "tar", body=f'[[ "$*" == "{INSTALL[8:]} tar" ]] && {{\n{CONFIGURE}}}'
        )
        updates = Updates(lambda: CLEAN_UP)
        thread = threading.Thread(target=machine, daemon=True)
        thread.start()
        assert not updates.install()
        thread.join(5)
        assert host.calls[-1] == "configured"
        assert host.left.read_text().strip() == ""

    def test_should_name_no_package_that_an_earlier_group_brought(
        self, host: Host
    ) -> None:
        """apt-get marks a named package that is up to date as manually installed."""
        names = [f"lib{i}" for i in range(GROUP + 2)]
        # The last package comes with the first group, as a dependency.
        host.backlog(
            *names, body=f'[[ "$*" == *" lib0 "* ]] && set -- "$@" {names[-1]}'
        )
        assert Updates(lambda: CLEAN_UP).install()
        assert host.groups == [names[:GROUP], [names[GROUP]]]

    def test_should_end_the_download_of_a_group_at_a_stop(self, host: Host) -> None:
        host.backlog(
            "tar", body=f'[[ "$*" == *--download-only* ]] && {{\n{UPGRADE}\n}}'
        )

        def machine() -> None:
            host.wait_until_runs()
            updates.stop()

        updates = Updates(lambda: CLEAN_UP)
        thread = threading.Thread(target=machine, daemon=True)
        thread.start()
        assert not updates.install()
        thread.join(5)
        assert host.calls[-1] == "finished"
        assert host.groups == []

    def test_should_not_install_a_group_whose_download_fails(self, host: Host) -> None:
        host.backlog("tar", body='[[ "$*" == *--download-only* ]] && exit 100')
        assert not Updates(lambda: CLEAN_UP).install()
        assert host.groups == []
        assert host.calls[-1] == "unattended-upgrade"

    def test_should_repair_apt_when_it_cannot_list_the_updates(
        self, host: Host
    ) -> None:
        host.backlog(
            "tar",
            body=f"""[[ "$*" == *--no-download*{FIX} ]] && echo > "$LEFT.fixed"
[[ "$1" == upgrade && ! -e "$LEFT.fixed" ]] && exit 100""",
        )
        assert Updates(lambda: CLEAN_UP).install()
        assert host.calls[2:6] == [DPKG, f"{DOWNLOAD} {FIX}", f"{INSTALL} {FIX}", LIST]
        assert host.groups[1:] == [["tar"]]

    def test_should_end_when_apt_stays_broken(self, host: Host) -> None:
        host.set("apt-get", '[[ "$1" != upgrade ]] || exit 100')
        assert not Updates(lambda: CLEAN_UP).install()
        assert "unattended-upgrade" not in host.calls

    def test_should_go_on_after_a_group_that_fails(self, host: Host) -> None:
        names = [f"lib{i}" for i in range(GROUP + 5)]
        host.backlog(*names, body='[[ "$*" == *"-download lib0 "* ]] && exit 1')
        assert not Updates(lambda: CLEAN_UP).install()
        assert host.groups == [names[:GROUP], names[GROUP:]]
        assert host.calls[-1] == "unattended-upgrade"

    def test_should_not_clean_up_with_more_than_a_group_left(self, host: Host) -> None:
        names = [f"lib{i}" for i in range(GROUP + 1)]
        host.backlog(*names, body='[[ "$*" == *"--no-download"* ]] && exit 1')
        assert not Updates(lambda: CLEAN_UP).install()
        assert host.groups == [names[:GROUP], names[GROUP:]]
        assert "unattended-upgrade" not in host.calls

    def test_should_let_the_package_in_progress_finish_when_no_time_is_left(
        self, host: Host
    ) -> None:
        host.set("unattended-upgrade", UPGRADE)

        def left() -> Iterator[float]:
            yield 30
            host.wait_until_runs()
            yield 0

        assert not Updates(left().__next__).step("unattended-upgrade")
        assert host.calls[-1] == "finished"

    def test_should_not_start_a_step_with_no_time_left(self, host: Host) -> None:
        assert not Updates(lambda: 0).install()
        assert not host.log.exists()

    def test_should_end_a_step_that_a_stop_met_at_its_start(self, host: Host) -> None:
        host.set("apt-get", "exec sleep 30")
        calls = 0

        def left() -> float:
            nonlocal calls
            calls += 1
            # The first call is the check, right before the process starts.
            if calls == 1:
                updates.stopped = False
                updates.stop()
            return 30

        updates = Updates(left)
        assert not updates.step("apt-get", "update")

    @pytest.mark.parametrize("tool", ["apt-get", "unattended-upgrade"])
    def test_should_report_a_step_that_fails(self, host: Host, tool: str) -> None:
        host.set(tool, "exit 1")
        assert not Updates(lambda: CLEAN_UP).install()
        assert host.calls[-1].startswith(tool)


class TestAvailable:
    def test_should_take_only_the_security_updates_of_ubuntu(self, host: Host) -> None:
        lines = [
            "Inst tar [1] (2 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security "
            "[amd64])",
            "Inst libc6:i386 [1] (2 Ubuntu:24.04/noble-security [i386]) [libc6:amd64 ]",
            "Inst linux-image-7 (7 Ubuntu:24.04/noble-security [amd64])",
            "Inst rsync [1] (2 Ubuntu:24.04/noble-updates [all])",
            "Inst docker-ce [1] (2 Docker CE:noble [amd64])",
            "Conf tar (2 Ubuntu:24.04/noble-security [amd64])",
        ]
        host.set("apt-get", "\n".join(f"echo '{line}'" for line in lines))
        assert available() == ["tar", "libc6:i386"]

    def test_should_tell_an_error_from_no_updates(self, host: Host) -> None:
        assert available() == []
        host.set("apt-get", "exit 100")
        assert available() is None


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
        ("count", "status"),
        [(0, "COMPLIANT"), (3, "NON_COMPLIANT"), (None, "NON_COMPLIANT")],
    )
    def test_should_replace_the_report_of_the_instance(
        self, count: int | None, status: str
    ) -> None:
        ssm = SSM()
        report(ssm, instance="i-0f44", count=count, now=NOW)
        assert ssm.items[0]["ResourceId"] == "i-0f44"
        assert ssm.items[0]["ExecutionSummary"] == {"ExecutionTime": NOW}
        assert ssm.items[0]["Items"][0]["Status"] == status
        number = "an unknown number of" if count is None else count
        assert ssm.items[0]["Items"][0]["Title"] == f"{number} security updates left"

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


class Boot:
    """Runs main in a boot, with the calls to systemd and SSM recorded."""

    def __init__(self, stamp: Path) -> None:
        self.stamp = stamp
        self.ssm = SSM()
        self.ready = threading.Event()
        # What the machine had done when the runner could start.
        self.reports_at_ready = -1

    def on_ready(self) -> None:
        if not self.ready.is_set():
            self.reports_at_ready = len(self.ssm.items)
        self.ready.set()

    def run(self, *, uptime: float = 10, count: int | Callable[[], int] = 0) -> int:
        return main(
            ready=self.on_ready,
            stamp=self.stamp,
            uptime=lambda: uptime,
            count=count if callable(count) else lambda: count,
            whoami=lambda: ME,
            connect=self.ssm.connect,
        )

    @property
    def next_run(self) -> float:
        return self.stamp.stat().st_mtime - time.time()


@pytest.fixture
def boot(host: Host, tmp_path: Path) -> Boot:
    return Boot(tmp_path / "stamp")


class TestMain:
    def test_should_start_the_runner_before_it_reports(
        self, host: Host, boot: Boot
    ) -> None:
        assert boot.run(count=2) == 0
        assert boot.reports_at_ready == 0
        assert boot.ssm.region == "us-east-2"
        assert boot.ssm.items[0]["ResourceId"] == "i-0f44"
        assert boot.ssm.items[0]["Items"][0]["Title"] == "2 security updates left"

    def test_should_report_when_apt_is_broken(self, host: Host, boot: Boot) -> None:
        host.set("apt-get", '[[ "$1" != upgrade ]] || exit 100')
        tool = host.set("apt-check", "exit 255")
        assert boot.run(count=lambda: pending(str(tool))) == 0
        assert boot.ssm.items[0]["Items"][0]["Status"] == "NON_COMPLIANT"
        assert boot.next_run <= RETRY

    def test_should_run_once_in_the_interval(self, host: Host, boot: Boot) -> None:
        boot.run()
        assert INTERVAL - 60 < boot.next_run <= INTERVAL
        assert host.calls == [DPKG, UPDATE, LIST, LIST, "unattended-upgrade"]
        boot.ready.clear()
        assert boot.run() == 0
        assert boot.ready.is_set()
        assert host.calls.count("unattended-upgrade") == 1
        assert len(boot.ssm.items) == 1

    def test_should_repair_dpkg_at_a_boot_with_no_run_due(
        self, host: Host, boot: Boot
    ) -> None:
        postpone(boot.stamp, until=time.time() + RETRY)
        boot.run()
        assert host.calls == [DPKG]

    def test_should_start_the_runner_while_dpkg_hangs(
        self, host: Host, boot: Boot
    ) -> None:
        host.set("dpkg", CONFIGURE)

        def runner() -> None:
            host.wait_until_runs()
            started.append(boot.ready.wait(5))
            host.let_go()

        started: list[bool] = []
        thread = threading.Thread(target=runner, daemon=True)
        thread.start()
        boot.run(uptime=READY_AT, count=9)
        thread.join(5)
        assert started == [True]
        # The repair ended by itself, and no later step started.
        assert host.calls == [DPKG, "configured"]

    def test_should_start_the_runner_when_the_updates_raise(
        self, host: Host, boot: Boot
    ) -> None:
        (host.bin / "dpkg").unlink()
        with pytest.raises(FileNotFoundError):
            boot.run()
        assert boot.ready.is_set()

    def test_should_go_on_later_after_a_run_that_did_not_end(
        self, host: Host, boot: Boot
    ) -> None:
        boot.run(uptime=STOP_AT, count=9)
        assert RETRY - 60 < boot.next_run <= RETRY
        assert boot.ssm.items[0]["Items"][0]["Status"] == "NON_COMPLIANT"
        os.utime(boot.stamp, (0, 0))
        boot.run()
        assert host.calls[-1] == "unattended-upgrade"

    def test_should_let_dpkg_finish_its_repair_when_the_machine_stops(
        self, host: Host, boot: Boot
    ) -> None:
        def machine() -> None:
            host.wait_until_runs()
            os.kill(os.getpid(), signal.SIGTERM)
            host.let_go()

        host.set("dpkg", CONFIGURE)
        thread = threading.Thread(target=machine, daemon=True)
        thread.start()
        boot.run()
        thread.join(5)
        assert host.calls == [DPKG, "configured"]

    def test_should_end_the_upgrade_after_its_package_when_the_machine_stops(
        self, host: Host, boot: Boot
    ) -> None:
        def machine() -> None:
            host.wait_until_runs()
            os.kill(os.getpid(), signal.SIGTERM)

        host.set("unattended-upgrade", UPGRADE)
        thread = threading.Thread(target=machine, daemon=True)
        thread.start()
        boot.run()
        thread.join(5)
        assert host.calls[-1] == "finished"


class TestService:
    """Tests for the files that updates_install.sh writes."""

    def test_should_not_let_apt_restart_services(self) -> None:
        """The apt hook of Ubuntu ignores restart unless a UI is set."""
        folder = Path(security_updates.__file__).parent
        script = (folder / "updates_install.sh").read_text()
        config = script[script.index("runners.conf << 'EOF'\n") :]
        assert config.splitlines()[1:4] == [
            "$nrconf{restart} = 'l';",
            "$nrconf{ui} = 'NeedRestart::UI::stdio';",
            "EOF",
        ]

    def test_should_start_the_runner_before_the_scaler_stops_the_instance(self) -> None:
        folder = Path(security_updates.__file__).parent
        unit = (folder / "updates_install.sh").read_text()
        unit = unit[unit.index("Description=Security updates") :]
        found = re.search(r"TimeoutStartSec=(\d+)", unit)
        grace = re.search(
            r'"--boot-grace",\n.*\n\s+default=(\d+) \* sy.TimeSpan.MINUTE',
            (folder / "controller.py").read_text(),
        )
        assert found is not None
        assert grace is not None
        assert "Type=notify\nNotifyAccess=all\n" in unit
        # A minute for the start of the instance and of the runner.
        assert STOP_AT < READY_AT < int(found[1]) <= int(grace[1]) * 60 - 60
