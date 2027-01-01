#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from datetime import UTC, datetime, timedelta, timezone
from typing import Any

import pytest
import synnax as sy

from updates_check import behind, main

NOW = datetime(2026, 12, 30, 12, tzinfo=UTC)


class SSM:
    """Stands in for the compliance summaries of one region, one report per page."""

    def __init__(self, *reports: dict) -> None:
        self.reports = reports

    def get_paginator(self, name: str, /) -> "SSM":
        assert name == "list_resource_compliance_summaries"
        return self

    def paginate(self, **kwargs: Any) -> Iterator[dict]:
        assert kwargs["Filters"][0]["Values"] == ["Custom:SecurityUpdates"]
        for r in self.reports:
            yield {"ResourceComplianceSummaryItems": [r]}


class AWS:
    def __init__(self, instances: dict[str, dict], **ssm: SSM) -> None:
        self.found = instances
        self.ssm = ssm

    def instances(self) -> dict[str, dict]:
        return self.found


def instance(**changes: Any) -> dict:
    return {
        "tags": {"RunnerOS": "linux"},
        "windows": False,
        "state": "stopped",
        **changes,
    }


def compliance(iid: str, *, status: str = "COMPLIANT", age: int = 0) -> dict:
    return {
        "ResourceId": iid,
        "Status": status,
        "ExecutionSummary": {"ExecutionTime": NOW - timedelta(days=age)},
    }


class TestBehind:
    def test_should_name_each_ubuntu_runner_that_is_behind(self) -> None:
        aws = AWS(
            {i: instance() for i in ("i-ok", "i-left", "i-old", "i-none")},
            use1=SSM(compliance("i-ok"), compliance("i-left", status="NON_COMPLIANT")),
            use2=SSM(compliance("i-old", age=8)),
        )
        assert behind(aws, now=sy.TimeStamp(NOW)) == {
            "i-left": "security updates left",
            "i-old": f"last report at {NOW - timedelta(days=8):%Y-%m-%d %H:%M} UTC",
            "i-none": "no report",
        }

    def test_should_print_a_local_report_time_in_utc(self) -> None:
        report = compliance("i-old")
        local = datetime(2026, 12, 1, 20, 30, tzinfo=timezone(timedelta(hours=-5)))
        report["ExecutionSummary"]["ExecutionTime"] = local
        aws = AWS({"i-old": instance()}, use1=SSM(report))
        assert behind(aws, now=sy.TimeStamp(NOW)) == {
            "i-old": "last report at 2026-12-02 01:30 UTC"
        }

    @pytest.mark.parametrize(
        "changes", [{"tags": {}}, {"windows": True}, {"state": "terminated"}]
    )
    def test_should_skip_an_instance_that_is_no_ubuntu_runner(
        self, changes: dict
    ) -> None:
        aws = AWS({"i-other": instance(**changes)}, use1=SSM())
        assert behind(aws, now=sy.TimeStamp(NOW)) == {}


class TestMain:
    def test_should_fail_when_a_runner_is_behind(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert main(AWS({"i-none": instance()}, use1=SSM())) == 1
        assert capsys.readouterr().out == (
            "i-none: no report\n1 runners behind on security updates\n"
        )

    def test_should_pass_when_every_runner_is_up_to_date(self) -> None:
        report = compliance("i-ok")
        report["ExecutionSummary"]["ExecutionTime"] = datetime.now(UTC)
        assert main(AWS({"i-ok": instance()}, use1=SSM(report))) == 0
