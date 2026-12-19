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
from pathlib import Path

import pytest
from scripts_common import write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "run_preview_command.sh"

# Answers each status query with the next line of statuses, InProgress once they run
# out, and no invocation for the line "missing".
FAKE_AWS = """#!/usr/bin/env bash
echo "$*" >> "$FAKE_DIR/calls"
case "$*" in
    *send-command*) echo command-1 ;;
    *"--query [Status, StatusDetails]"*)
        status=$(head -n 1 "$FAKE_DIR/statuses")
        sed -i.bak 1d "$FAKE_DIR/statuses"
        if [[ $status == missing ]]; then
            echo "InvocationDoesNotExist" >&2
            exit 254
        fi
        printf '%s\n' "${status:-InProgress}"
        ;;
    *) echo "host output" ;;
esac
"""


class Host:
    """A fake AWS CLI that plays back command statuses."""

    def __init__(self, path: Path) -> None:
        self.path = path
        bin_dir = write_stubs(path / "bin", {"aws": FAKE_AWS, "sleep": "#!/bin/sh\n"})
        (path / "calls").touch()
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
            "FAKE_DIR": str(path),
            "COMMAND": "/usr/local/bin/preview up 12 image",
            "INSTANCE": "i-123",
        }

    def run(self, *statuses: str) -> subprocess.CompletedProcess[str]:
        (self.path / "statuses").write_text("".join(f"{s}\n" for s in statuses))
        return subprocess.run(
            [str(SCRIPT)], env=self.env, capture_output=True, text=True
        )

    def calls(self) -> list[str]:
        return (self.path / "calls").read_text().splitlines()


@pytest.fixture
def host(tmp_path: Path) -> Host:
    return Host(tmp_path)


class TestRunPreviewCommand:
    """Tests for sending a command to the preview host and waiting for it."""

    def test_success(self, host: Host) -> None:
        result = host.run("InProgress", "Success")
        assert result.returncode == 0
        assert "host output" in result.stdout
        assert "Status: Success" in result.stdout
        send = host.calls()[0]
        assert "--instance-ids i-123" in send
        assert "--document-name synnax-preview" in send
        params = json.loads(send.split("--parameters ")[1].split(" --timeout")[0])
        assert params == {"commands": ["/usr/local/bin/preview up 12 image"]}

    def test_document(self, host: Host) -> None:
        host.env["DOCUMENT"] = "AWS-RunShellScript"
        assert host.run("Success").returncode == 0
        assert "--document-name AWS-RunShellScript" in host.calls()[0]

    def test_failure(self, host: Host) -> None:
        result = host.run("Failed")
        assert result.returncode != 0
        assert "Status: Failed" in result.stdout

    def test_missing_invocation(self, host: Host) -> None:
        result = host.run("missing", "Success")
        assert result.returncode == 0
        assert "Status: Success" in result.stdout

    def test_timeout(self, host: Host) -> None:
        host.env["WAIT_SECONDS"] = "0"
        result = host.run()
        assert result.returncode != 0
        assert "Status: InProgress" in result.stdout
        assert "--timeout-seconds 0 " in host.calls()[0]
        polls = [c for c in host.calls() if "--query [Status" in c]
        assert len(polls) == 1

    def test_delayed(self, host: Host) -> None:
        result = host.run("Pending\tDelayed", "Pending\tDelayed", "Success\tSuccess")
        assert result.returncode == 0
        assert result.stdout.count("Pending: Delayed after") == 1
        assert "Success: Success after" in result.stdout
        assert "Status: Success" in result.stdout

    @pytest.mark.parametrize("missing", ["COMMAND", "INSTANCE"])
    def test_missing_variable(self, host: Host, missing: str) -> None:
        del host.env[missing]
        result = host.run("Success")
        assert result.returncode != 0
        assert missing in result.stderr
        assert host.calls() == []
