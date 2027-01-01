#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Lists each Ubuntu runner that is behind on security updates, from the reports of
security_updates.py in SSM Compliance. Stopped runners count too. Fails when one is
behind.

    uv run updates_check.py

Needs AWS credentials that can describe instances and list compliance summaries. The
output names machines that lack updates, so keep it out of public logs.
"""

from collections.abc import Iterable, Mapping
from datetime import UTC
from typing import Any, Protocol

import synnax as sy

from aws import AWS
from common import GONE
from security_updates import COMPLIANCE_TYPE

# A runner reports at its first boot of each day, and the pools use each one every week.
LIMIT = 7 * sy.TimeSpan.DAY


class Paginator(Protocol):
    def paginate(self, **kwargs: Any) -> Iterable[Mapping[str, Any]]: ...


class Summaries(Protocol):
    def get_paginator(self, name: Any, /) -> Any: ...


class Fleet(Protocol):
    """The AWS calls behind() makes, as aws.AWS has them."""

    @property
    def ssm(self) -> Mapping[str, Summaries]: ...

    def instances(self) -> dict[str, dict]: ...


def reports(ssm: Summaries) -> dict[str, dict]:
    """The latest report of each instance in the region of ssm, by instance ID."""
    pages: Paginator = ssm.get_paginator("list_resource_compliance_summaries")
    return {
        item["ResourceId"]: item
        for page in pages.paginate(
            Filters=[
                {"Key": "ComplianceType", "Values": [COMPLIANCE_TYPE], "Type": "EQUAL"}
            ]
        )
        for item in page["ResourceComplianceSummaryItems"]
    }


def behind(aws: Fleet, *, now: sy.TimeStamp) -> dict[str, str]:
    """Why each Ubuntu runner that is behind counts as behind, by instance ID."""
    found = {iid: r for ssm in aws.ssm.values() for iid, r in reports(ssm).items()}
    why: dict[str, str] = {}
    for iid, info in aws.instances().items():
        if "RunnerOS" not in info["tags"] or info["windows"] or info["state"] in GONE:
            continue
        if (item := found.get(iid)) is None:
            why[iid] = "no report"
            continue
        at = item["ExecutionSummary"]["ExecutionTime"]
        if now - sy.TimeStamp(at) > LIMIT:
            why[iid] = f"last report at {at.astimezone(UTC):%Y-%m-%d %H:%M} UTC"
        elif item["Status"] != "COMPLIANT":
            why[iid] = "security updates left"
    return why


def main(aws: Fleet | None = None) -> int:
    why = behind(aws or AWS(), now=sy.TimeStamp.now())
    for iid, reason in sorted(why.items()):
        print(f"{iid}: {reason}")
    print(f"{len(why)} runners behind on security updates")
    return 1 if why else 0


if __name__ == "__main__":
    raise SystemExit(main())
