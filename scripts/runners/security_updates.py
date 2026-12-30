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

Whatever happens, this reports ready READY_AT seconds after the boot. A package still in
progress then finishes beside the runner, because a dpkg that is killed breaks apt.

unattended-upgrade installs only from the origins that Ubuntu allows by default, so
packages from other sources, such as Docker and LLVM, keep their versions. The packages
that a run installed before it was cut short stay, so the next run has fewer left.
"""

import json
import os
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
    """One run of the package tools. After stop(), dpkg and the package in progress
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
        subprocess.run(
            ["dpkg", "--force-confdef", "--force-confold", "--configure", "-a"],
            check=False,
        )

    def install(self) -> bool:
        """Installs the security updates.

        :returns: whether every step ended by itself, with no error."""
        return self.step("apt-get", "update", "-qq") and self.step("unattended-upgrade")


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


def report(ssm: Compliance, *, instance: str, count: int, now: datetime) -> None:
    """Replaces the report of the instance, which SSM keeps while it is stopped."""
    ssm.put_compliance_items(
        ResourceId=instance,
        ResourceType="ManagedInstance",
        ComplianceType=COMPLIANCE_TYPE,
        ExecutionSummary={"ExecutionTime": now},
        Items=[
            {
                "Id": "pending",
                "Title": "Security updates that are not installed",
                "Severity": "HIGH",
                "Status": "NON_COMPLIANT" if count else "COMPLIANT",
                "Details": {"Count": str(count)},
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
    left = count()
    print(f"{left} security updates left", flush=True)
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
