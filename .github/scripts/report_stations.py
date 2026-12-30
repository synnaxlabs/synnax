#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the problems that the jobs of check.stations.yaml found.

A difference and a station that could not be read get different words. Prints nothing
about a station that a hardware test kept from its check, unless the test blocks the
station for too long or the runner of the station is offline.

Usage: report_stations.py. NEEDS holds the `needs` context of the job as JSON. Exits
with 1 when there is a problem.
"""

import json
import os
import sys
from collections.abc import Mapping
from datetime import UTC, datetime, timedelta
from typing import Any

JOBS = {
    "network": {
        "server_1": "synnax-server-1",
        "server_2": "synnax-server-2",
        "cx_1": "synnax-cx-1",
    },
    "mac": {"server_3": "synnax-server-3"},
}
"""The stations of each job by the output that holds their problems. The first station
of a job runs it."""

SHARED = "network"
"""The job whose stations the hardware tests use."""

BLOCKED = timedelta(hours=4)
"""How long a hardware test may keep the check away without a report. A run with its
build takes up to about 3.5 hours."""


def report(needs: Mapping[str, Any], now: datetime) -> list[str]:
    """Returns one line for the differences and one for the failed reads, if any."""
    plan = needs["plan"]
    since = plan["outputs"].get("since")
    blocked = bool(since) and now - datetime.fromisoformat(since) >= BLOCKED
    differs: list[str] = []
    unread: list[str] = []
    for job, stations in JOBS.items():
        outputs = needs[job]["outputs"]
        for output, host in stations.items():
            if outputs.get(output):
                problems = json.loads(outputs[output])
                differs += [f"{host}: {text}" for text in problems["differs"]]
                unread += [f"{host}: {text}" for text in problems["unread"]]
            elif plan["result"] != "success":
                unread.append(f"{host}: the check could not start")
            elif plan["outputs"].get(job) != "true":
                runner = next(iter(stations.values()))
                unread.append(f"{host}: the runner on {runner} is offline")
            elif job == SHARED and blocked:
                unread.append(
                    f"{host}: a hardware test has waited or run since {since}"
                )
            elif job == SHARED and "true" in (
                plan["outputs"].get("busy"),
                outputs.get("busy"),
            ):
                continue
            else:
                unread.append(f"{host}: its check did not finish")
    lines = []
    if differs:
        lines.append(
            "Test station software differs from its definition: "
            f"{'; '.join(differs)}. Correct the station or its file in"
            " infra/hitl-stations."
        )
    if unread:
        lines.append(
            "Test station software could not be read, so it may still be right: "
            f"{'; '.join(unread)}."
        )
    return lines


def main() -> None:
    lines = report(json.loads(os.environ["NEEDS"]), datetime.now(UTC))
    print("\n".join(lines) or "No problem found.")
    sys.exit(1 if lines else 0)


if __name__ == "__main__":
    main()
