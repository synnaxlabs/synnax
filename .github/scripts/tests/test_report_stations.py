#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import json
import os
import subprocess
import sys
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
import yaml

from check_station import STATIONS
from report_stations import JOBS, SHARED, report

SCRIPTS = Path(__file__).resolve().parents[1]
WORKFLOW = SCRIPTS.parent / "workflows" / "check.stations.yaml"

NOW = datetime(2026, 12, 30, 14, 30, tzinfo=UTC)
OK = json.dumps({"differs": [], "unread": []})


def needs(**changes: dict[str, Any]) -> dict[str, Any]:
    """Returns the `needs` context of a run that found no problem, with changes to the
    outputs of its jobs."""
    outputs: dict[str, dict[str, Any]] = {
        "plan": {"busy": "false", "network": "true", "mac": "true"},
        "network": {"busy": "false", "server_1": OK, "server_2": OK, "cx_1": OK},
        "mac": {"server_3": OK},
    }
    return {
        job: {"result": "success", "outputs": found | changes.get(job, {})}
        for job, found in outputs.items()
    }


class TestReport:
    def test_no_problem(self) -> None:
        """Should report nothing when each station matches."""
        assert report(needs(), NOW) == []

    def test_kinds(self) -> None:
        """Should use different words for a difference and for a failed read."""
        lines = report(
            needs(
                network={
                    "server_1": json.dumps(
                        {
                            "differs": ["openssh: expected 2, found 1"],
                            "unread": ["ntp: could not read: no access"],
                        }
                    ),
                    "cx_1": json.dumps(
                        {
                            "differs": [],
                            "unread": ["was not checked: SSH could not connect"],
                        }
                    ),
                }
            ),
            NOW,
        )
        assert lines == [
            "Test station software differs from its definition: synnax-server-1: "
            "openssh: expected 2, found 1. Correct the station or its file in "
            "infra/hitl-stations.",
            "Test station software could not be read, so it may still be right: "
            "synnax-server-1: ntp: could not read: no access; synnax-cx-1: was not "
            "checked: SSH could not connect.",
        ]

    def test_offline_runner(self) -> None:
        """Should name each station that an offline runner kept from its check, and
        still report the others."""
        context = needs(
            plan={"network": "false"},
            mac={"server_3": json.dumps({"differs": ["os: old"], "unread": []})},
        )
        context["network"] = {"result": "skipped", "outputs": {}}
        differs, unread = report(context, NOW)
        assert "synnax-server-3: os: old" in differs
        for host in ("synnax-server-1", "synnax-server-2", "synnax-cx-1"):
            assert f"{host}: the runner on synnax-server-1 is offline" in unread

    def test_unfinished_check(self) -> None:
        """Should report a check that gave no result."""
        (unread,) = report(needs(network={"server_2": ""}), NOW)
        assert "synnax-server-2: its check did not finish" in unread
        assert "synnax-cx-1" not in unread

    def test_failed_plan(self) -> None:
        """Should report each station when the run could not look for a test."""
        skipped = {"result": "skipped", "outputs": {}}
        plan = {"result": "failure", "outputs": {}}
        (unread,) = report({"plan": plan, "network": skipped, "mac": skipped}, NOW)
        assert unread.count("the check could not start") == 4

    @pytest.mark.parametrize(
        ("since", "online", "cause"),
        [
            ("2026-12-30T10:31:00Z", "true", None),
            (
                "2026-12-30T10:30:00Z",
                "true",
                "a hardware test has waited or run since 2026-12-30T10:30:00Z",
            ),
            (
                "2026-12-30T10:31:00Z",
                "false",
                "the runner on synnax-server-1 is offline",
            ),
        ],
    )
    def test_hardware_test(self, since: str, online: str, cause: str | None) -> None:
        """Should stay quiet about the stations of a hardware test, unless it blocks
        them for hours or their runner is offline. Should still report the Mac."""
        busy = {"busy": "true", "since": since, "network": online}
        context = needs(
            plan=busy,
            mac={"server_3": json.dumps({"differs": ["os: old"], "unread": []})},
        )
        context[SHARED] = {"result": "skipped", "outputs": {}}
        differs, *unread = report(context, NOW)
        assert "synnax-server-3: os: old" in differs
        if cause is None:
            assert unread == []
        else:
            assert all(
                f"{host}: {cause}" in unread[0] for host in JOBS[SHARED].values()
            )

    def test_hardware_test_and_mac(self) -> None:
        """Should report a Mac that is offline or has no result while a test runs."""
        busy = {"busy": "true", "since": "2026-12-30T14:00:00Z"}
        (unread,) = report(
            needs(plan=busy | {"mac": "false"}, mac={"server_3": ""}), NOW
        )
        assert "the runner on synnax-server-3 is offline" in unread
        (unread,) = report(needs(plan=busy, mac={"server_3": ""}), NOW)
        assert "synnax-server-3: its check did not finish" in unread

    def test_late_hardware_test(self) -> None:
        """Should stay quiet when a hardware test started after the first look."""
        late = dict.fromkeys(("server_1", "server_2", "cx_1"), "") | {"busy": "true"}
        assert report(needs(network=late), NOW) == []


class TestMain:
    @pytest.mark.parametrize(
        ("context", "code", "text"),
        [
            (needs(), 0, "No problem found."),
            (needs(mac={"server_3": ""}), 1, "synnax-server-3: its check did not"),
        ],
    )
    def test_exit_code(self, context: dict[str, Any], code: int, text: str) -> None:
        """Should fail when there is a problem, so the workflow posts it."""
        run = subprocess.run(
            [sys.executable, SCRIPTS / "report_stations.py"],
            env={**os.environ, "NEEDS": json.dumps(context)},
            capture_output=True,
            text=True,
        )
        assert run.returncode == code
        assert text in run.stdout


class TestWorkflow:
    def test_stations(self) -> None:
        """Should check each station but the cRIO, and pass each result on."""
        jobs = yaml.safe_load(WORKFLOW.read_text())["jobs"]
        for job, stations in JOBS.items():
            for output, host in stations.items():
                value = f"${{{{ steps.{output}.outputs.{output} }}}}"
                assert jobs[job]["outputs"][output] == value
                (step,) = [s for s in jobs[job]["steps"] if s.get("id") == output]
                assert f" {host} " in step["run"]
                assert step["run"].strip().endswith(f"--output {output}")
                # A station that is off must not stop the checks after it.
                assert step["continue-on-error"] is True
        hosts = {host for stations in JOBS.values() for host in stations.values()}
        assert {p.stem for p in STATIONS.glob("*.toml")} - hosts == {"synnax-crio-1"}

    def test_hardware_test_group(self) -> None:
        """Should stay out of the group of the hardware tests, where a waiting check
        would cancel a waiting test."""
        workflow = yaml.safe_load(WORKFLOW.read_text())
        assert workflow["concurrency"]["group"] != "hitl"

    def test_hardware_test_gate(self) -> None:
        """Should hold back only the stations that the hardware tests use."""
        jobs = yaml.safe_load(WORKFLOW.read_text())["jobs"]
        gated = {job for job in JOBS if "outputs.busy" in jobs[job]["if"]}
        assert gated == {SHARED}
