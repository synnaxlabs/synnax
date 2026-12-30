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
from pathlib import Path
from typing import Any

import pytest
import yaml

from check_station import STATIONS
from report_stations import JOBS, report

SCRIPTS = Path(__file__).resolve().parents[1]
WORKFLOW = SCRIPTS.parent / "workflows" / "check.stations.yaml"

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
        assert report(needs()) == []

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
            )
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
        differs, unread = report(context)
        assert "synnax-server-3: os: old" in differs
        for host in ("synnax-server-1", "synnax-server-2", "synnax-cx-1"):
            assert f"{host}: the runner on synnax-server-1 is offline" in unread

    def test_unfinished_check(self) -> None:
        """Should report a check that gave no result."""
        (unread,) = report(needs(network={"server_2": ""}))
        assert "synnax-server-2: its check did not finish" in unread
        assert "synnax-cx-1" not in unread

    def test_failed_plan(self) -> None:
        """Should report each station when the run could not look for a test."""
        skipped = {"result": "skipped", "outputs": {}}
        plan = {"result": "failure", "outputs": {}}
        (unread,) = report({"plan": plan, "network": skipped, "mac": skipped})
        assert unread.count("the check could not start") == 4

    def test_hardware_test(self) -> None:
        """Should stay quiet about a station that a hardware test kept busy."""
        skipped = {"result": "skipped", "outputs": {}}
        plan = {"result": "success", "outputs": {"busy": "true"}}
        assert report({"plan": plan, "network": skipped, "mac": skipped}) == []
        late = needs(network=dict.fromkeys(("server_1", "server_2", "cx_1"), ""))
        late["network"]["outputs"]["busy"] = "true"
        assert report(late) == []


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
