#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Installs the Ubuntu security updates of a runner, then reports to SSM Compliance
whether any are left. updates_check.py reads the reports.

Runs on each Ubuntu runner at boot, from runner-updates.service. The GitHub runner
starts once this reports ready, so no job is on the machine during the updates. The
timers of Ubuntu cannot do this: a runner is stopped between jobs, so a missed timer
fires minutes after a boot, in the middle of a job.

Whatever happens, this reports ready READY_AT seconds after the boot. Packages still in
progress then finish beside the runner, because a dpkg that is killed breaks apt.

apt-get installs the updates in small groups. The groups that a run installed before it
was cut short stay, so the next run has fewer left. Once at most a group is left,
unattended-upgrade removes the old kernels. It cannot do a backlog: it plans for minutes
before it installs the first package, and a stop takes it up to a minute. Both take only
the security updates of Ubuntu, so packages from other sources, such as Docker and LLVM,
keep their versions.
"""

import json
import os
import re
import signal
import socket
import subprocess
import threading
import time
import urllib.request
from collections.abc import Callable
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import Any, Protocol

import boto3
from botocore.config import Config

# Seconds after the boot. The scaler stops a runner that is offline 4 minutes after its
# start, so READY_AT leaves time for the start of the instance and of the runner.
STOP_AT = 110
READY_AT = 150
# Seconds from a run that ended by itself to the next one, and from one that did not. A
# run that always fails then slows one boot an hour, not each one.
INTERVAL = 24 * 60 * 60
RETRY = 60 * 60
# Packages in one apt-get install, which nothing stops. One that starts at STOP_AT must
# end by READY_AT.
GROUP = 10
# The seconds that unattended-upgrade needs when at most a group is left.
CLEAN_UP = 60
# Takes the version from the security pocket, also when noble-updates has a newer one.
SECURITY = "--target-release=/-security$/"
# Keeps the changed config files of the machine, with no question.
KEEP_CONFIG = ("--force-confdef", "--force-confold")
INSTALL = (
    *("apt-get", "install", "-qq", "--yes", "--only-upgrade", "--no-remove", SECURITY),
    *(f"--option=Dpkg::Options::={option}" for option in KEEP_CONFIG),
)
# A line of apt-get -s for an update, not a new package:
# Inst tar [1.35-3] (1.35-3ubuntu0.5 Ubuntu:24.04/noble-security [amd64])
UPDATE = re.compile(
    r"^Inst (\S+) \[[^]]*\] \([^)]*\bUbuntu:[^ /]+/\w+-security\b", re.MULTILINE
)
COMPLIANCE_TYPE = "Custom:SecurityUpdates"
# Its change time is the time from which the next run is due.
STAMP = Path(__file__).with_name("security_updates.next")
# Prints "<updates>;<security updates>" on stderr.
APT_CHECK = "/usr/lib/update-notifier/apt-check"
IDENTITY = "http://169.254.169.254/latest/dynamic/instance-identity/document"
IMDS_TOKEN = "http://169.254.169.254/latest/api/token"
TIMEOUTS = Config(connect_timeout=5, read_timeout=5, retries={"max_attempts": 2})


class Compliance(Protocol):
    def put_compliance_items(self, **kwargs: Any) -> object: ...


def due(stamp: Path, *, now: float) -> bool:
    try:
        return now >= stamp.stat().st_mtime
    except FileNotFoundError:
        return True


def postpone(stamp: Path, *, until: float) -> None:
    stamp.touch()
    os.utime(stamp, (until, until))


def socket_address(name: str) -> str:
    """The address of a socket that systemd names. It writes the first byte of an
    abstract one, which is zero, as @."""
    return "\0" + name[1:] if name.startswith("@") else name


def notify_ready(name: str) -> None:
    """Tells systemd, at its notify socket, that the GitHub runner can start."""
    with socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM) as s:
        s.sendto(b"READY=1", socket_address(name))


class Updates:
    """One run of the package tools. After stop(), dpkg and the packages in progress
    finish, and no later step starts.

    :param left: The seconds left for the run. At 0 it stops by itself.
    """

    def __init__(self, left: Callable[[], float]) -> None:
        self.left = left
        self.stopped = False
        self.process: subprocess.Popen[bytes] | None = None

    def stop(self, *_: object) -> None:
        self.stopped = True
        if self.process is not None:
            self.process.terminate()

    def step(self, *command: str) -> bool:
        """Runs a command that a SIGTERM ends cleanly.

        :returns: whether it ended by itself, with no error."""
        if self.stopped or self.left() <= 0:
            return False
        self.process = subprocess.Popen(command)
        # A stop between the check and the start found no process to end.
        if self.stopped:
            self.process.terminate()
        try:
            self.process.wait(max(self.left(), 0))
        except subprocess.TimeoutExpired:
            self.stop()
        code = self.process.wait()
        self.process = None
        return code == 0 and not self.stopped

    def repair(self) -> None:
        """Finishes the work of a dpkg that was cut short, such as by a crash of the
        machine. Until then, each apt-get install fails, in every job. A kill would cut
        it short again, so nothing stops it."""
        subprocess.run(["dpkg", *KEEP_CONFIG, "--configure", "-a"], check=False)

    def apt_install(self, *arguments: str) -> bool:
        """Installs packages. A stop ends the download, but not the install: a SIGTERM
        would end apt-get and leave its dpkg behind.

        :returns: whether it ended with no error."""
        if not self.step(*INSTALL, "--download-only", *arguments):
            return False
        command = [*INSTALL, "--no-download", *arguments]
        return subprocess.run(command, check=False).returncode == 0

    def available(self) -> list[str] | None:
        """The packages that have a security update, in the order apt-get installs them.
        None when apt-get cannot tell, even after a repair."""
        if (names := available()) is None and not self.stopped:
            # A package that failed partway. dpkg finishes it, or apt-get gets what it
            # needs.
            self.repair()
            self.apt_install("--fix-broken")
            names = available()
        return names

    def install_groups(self) -> bool:
        """Installs the security updates, a group at a time. Tries each package once, so
        a download that fails does not hold back the other groups. A package that dpkg
        cannot configure does, until its cause is gone.

        :returns: whether every group ended with no error, and none is left."""
        ok = True
        tried: set[str] = set()
        while not self.stopped and self.left() > 0:
            # Read again for each group, as a group installs what its packages need. An
            # install of a package that is up to date marks it as manually installed.
            if (names := self.available()) is None:
                return False
            group = [name for name in names if name not in tried][:GROUP]
            if not group:
                return ok
            tried.update(group)
            ok = self.apt_install(*group) and ok
        return False

    def install(self) -> bool:
        """Installs the security updates.

        :returns: whether every step ended by itself, with no error."""
        if not self.step("apt-get", "update", "-qq"):
            return False
        ok = self.install_groups()
        if self.stopped or self.left() < CLEAN_UP:
            return False
        # Packages that fail each time must not keep the old kernels on the disk.
        if (names := available()) is None or len(names) > GROUP:
            return False
        return self.step("unattended-upgrade") and ok


def available() -> list[str] | None:
    """The packages that have a security update, or None when apt-get fails."""
    command = ["apt-get", "upgrade", "-s", "-qq", "--with-new-pkgs", SECURITY]
    result = subprocess.run(command, stdout=subprocess.PIPE, text=True, check=False)
    return UPDATE.findall(result.stdout) if result.returncode == 0 else None


def pending(apt_check: str = APT_CHECK) -> int:
    """The number of security updates that are not installed."""
    result = subprocess.run([apt_check], capture_output=True, text=True, check=True)
    return int(result.stderr.strip().split(";")[1])


def identity() -> dict[str, str]:
    """The instance identity document, from the instance metadata."""
    request = urllib.request.Request(
        IMDS_TOKEN,
        method="PUT",
        headers={"X-aws-ec2-metadata-token-ttl-seconds": "60"},
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        token = response.read().decode()
    request = urllib.request.Request(
        IDENTITY, headers={"X-aws-ec2-metadata-token": token}
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return dict(json.loads(response.read()))


def describe(count: int | None) -> str:
    return "an unknown number of" if count is None else str(count)


def report(ssm: Compliance, *, instance: str, count: int | None, now: datetime) -> None:
    """Replaces the report of the instance, which SSM keeps while it is stopped.

    :param count: The security updates left, or None when they cannot be counted."""
    ssm.put_compliance_items(
        ResourceId=instance,
        ResourceType="ManagedInstance",
        ComplianceType=COMPLIANCE_TYPE,
        ExecutionSummary={"ExecutionTime": now},
        Items=[
            {
                "Id": "pending",
                # SSM refuses a detail with a name of our own, so the count goes here.
                "Title": f"{describe(count)} security updates left",
                "Severity": "HIGH",
                "Status": "COMPLIANT" if count == 0 else "NON_COMPLIANT",
            }
        ],
    )


def client(region: str) -> Any:
    return boto3.client("ssm", region_name=region, config=TIMEOUTS)


def main(
    *,
    ready: Callable[[], None],
    stamp: Path = STAMP,
    # On Linux, the monotonic clock starts at the boot.
    uptime: Callable[[], float] = time.monotonic,
    count: Callable[[], int] = pending,
    whoami: Callable[[], dict[str, str]] = identity,
    connect: Callable[[str], Compliance] = client,
) -> int:
    updates = Updates(lambda: STOP_AT - uptime())
    # Before the first dpkg, which must not end with this process.
    signal.signal(signal.SIGTERM, updates.stop)
    timer = threading.Timer(max(READY_AT - uptime(), 0), ready)
    timer.daemon = True
    timer.start()
    try:
        # At each boot, as the last run may be why dpkg needs it.
        updates.repair()
        if not due(stamp, now=time.time()):
            print("the next security updates are not due", flush=True)
            return 0
        # Before the run, so a run that the machine does not survive counts too.
        postpone(stamp, until=time.time() + RETRY)
        if updates.install():
            postpone(stamp, until=time.time() + INTERVAL)
    finally:
        timer.cancel()
        ready()
    # The runner starts now, so nothing below delays it.
    left: int | None = None
    try:
        left = count()
    except subprocess.CalledProcessError as e:
        # A broken package fails the count too, and the report must still tell.
        print(f"cannot count the security updates: {e}", flush=True)
    print(f"{describe(left)} security updates left", flush=True)
    me = whoami()
    report(
        connect(me["region"]),
        instance=me["instanceId"],
        count=left,
        now=datetime.now(UTC),
    )
    return 0


if __name__ == "__main__":
    # Taken out, so no package tool can report ready.
    notify_socket = os.environ.pop("NOTIFY_SOCKET")
    raise SystemExit(main(ready=partial(notify_ready, notify_socket)))
