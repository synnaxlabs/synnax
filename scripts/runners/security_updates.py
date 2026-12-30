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
starts after it, so no job is on the machine and none can meet an apt lock or a service
that restarts. The timers of Ubuntu cannot do this: a runner is stopped between jobs, so
a missed timer fires minutes after a boot, in the middle of a job.

unattended-upgrade installs only from the origins that Ubuntu allows by default, so
packages from other sources, such as Docker and LLVM, keep their versions. One run that
ends in its budget is enough for INTERVAL. A run that does not goes on at the next boot.
"""

import json
import signal
import subprocess
import time
import urllib.request
from collections.abc import Callable
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, Protocol

import boto3
from botocore.config import Config

# The scaler stops a runner that is still offline 4 minutes after its start, so this
# leaves time for the boot, the package in progress, and the start of the runner.
BUDGET = 90  # seconds
INTERVAL = 24 * 60 * 60  # seconds
COMPLIANCE_TYPE = "Custom:SecurityUpdates"
# Holds the time of the last run that ended in its budget, as its change time.
STAMP = Path(__file__).with_name("security_updates.stamp")
# Prints "<updates>;<security updates>" on stderr.
APT_CHECK = "/usr/lib/update-notifier/apt-check"
IDENTITY = "http://169.254.169.254/latest/dynamic/instance-identity/document"
IMDS_TOKEN = "http://169.254.169.254/latest/api/token"
TIMEOUTS = Config(connect_timeout=5, read_timeout=5, retries={"max_attempts": 2})


class Compliance(Protocol):
    def put_compliance_items(self, **kwargs: Any) -> object: ...


def due(stamp: Path, *, now: float) -> bool:
    try:
        return now - stamp.stat().st_mtime >= INTERVAL
    except FileNotFoundError:
        return True


def install(*, budget: float) -> bool:
    """Installs the security updates for up to budget seconds, then ends after the
    package in progress. A SIGTERM to this process ends it in the same way.

    :returns: whether every step ended by itself, with no error.
    """
    end = time.monotonic() + budget
    # A stop of the machine can cut dpkg short, and apt refuses to work until this runs.
    subprocess.run(
        ["dpkg", "--force-confdef", "--force-confold", "--configure", "-a"], check=False
    )
    try:
        subprocess.run(["apt-get", "update", "-qq"], check=True, timeout=budget)
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as e:
        print(f"no new package lists: {e}", flush=True)
        return False
    upgrade = subprocess.Popen(["unattended-upgrade"])
    stopped = False

    def stop(*_: object) -> None:
        nonlocal stopped
        stopped = True
        upgrade.terminate()

    previous = signal.signal(signal.SIGTERM, stop)
    try:
        upgrade.wait(max(end - time.monotonic(), 0))
    except subprocess.TimeoutExpired:
        stop()
    code = upgrade.wait()
    signal.signal(signal.SIGTERM, previous)
    return code == 0 and not stopped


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
    stamp: Path = STAMP,
    budget: float = BUDGET,
    count: Callable[[], int] = pending,
    whoami: Callable[[], dict[str, str]] = identity,
    connect: Callable[[str], Compliance] = client,
) -> int:
    if not due(stamp, now=time.time()):
        print("security updates ran in the last day", flush=True)
        return 0
    if install(budget=budget):
        stamp.touch()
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
    raise SystemExit(main())
