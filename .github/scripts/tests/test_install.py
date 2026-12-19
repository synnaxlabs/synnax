#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
import json
import os
import re
import subprocess
from pathlib import Path

import pytest
from scripts_common import write_stubs

DEPLOY = Path(__file__).resolve().parents[3] / "deploy" / "preview"
SCRIPT = DEPLOY / "install.sh"

FAKE_TERRAFORM = """#!/usr/bin/env bash
case "$*" in
    *instance_id) echo i-123 ;;
    *host_env) cat "$FAKE_DIR/host_env" ;;
esac
"""

# Every setting preview.sh requires.
HOST_ENV = (
    "PREVIEW_DOMAIN=preview.example.com\n"
    "PREVIEW_ZONE_ID=Z123\n"
    "PREVIEW_ACME=/etc/caddy/acme\n"
    "PREVIEW_SITES=/etc/caddy/sites\n"
    "PREVIEW_TTL_DAYS=7\n"
    "PREVIEW_LICENSE_PARAMETER=/synnax-preview/license-key\n"
    "PREVIEW_LOGIN_PARAMETERS=/synnax-preview/oauth2-proxy\n"
    "PREVIEW_GITHUB_ORG=synnaxlabs\n"
    "PREVIEW_REGION=us-east-1\n"
    "PREVIEW_MAX=25\n"
    "PREVIEW_CPUS=0.25\n"
    "PREVIEW_MEMORY=256m\n"
    "PREVIEW_DEVICES_MEMORY=640m\n"
    "PREVIEW_GO_MEMORY=800MiB\n"
    "PREVIEW_SIM_CPUS=0.5\n"
    "PREVIEW_SIM_MEMORY=384m\n"
    "PREVIEW_LOGS=/var/log/caddy\n"
)

# Saves the SSM document and command, and reports that the command succeeded.
FAKE_AWS = """#!/usr/bin/env bash
case "$*" in
    *send-command*)
        while [[ $1 != --document-name ]]; do shift; done
        echo "$2" > "$FAKE_DIR/document"
        while [[ $1 != --parameters ]]; do shift; done
        echo "$2" > "$FAKE_DIR/parameters"
        echo command-1
        ;;
    *"--query [Status, StatusDetails]"*) echo Success ;;
    *) echo "host output" ;;
esac
"""


def install(tmp_path: Path, host_env: str) -> subprocess.CompletedProcess[str]:
    (tmp_path / "host_env").write_text(host_env)
    stubs = {"terraform": FAKE_TERRAFORM, "aws": FAKE_AWS, "sleep": "#!/bin/sh\n"}
    bin_dir = write_stubs(tmp_path / "bin", stubs)
    env = {
        **os.environ,
        "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
        "FAKE_DIR": str(tmp_path),
    }
    return subprocess.run([str(SCRIPT)], env=env, capture_output=True, text=True)


@pytest.fixture
def sent(tmp_path: Path) -> str:
    result = install(tmp_path, HOST_ENV)
    assert result.returncode == 0, result.stderr
    parameters = json.loads((tmp_path / "parameters").read_text())
    command: str = parameters["commands"][0]
    return command


def decoded(command: str, target: str) -> str:
    match = re.search(rf"echo (\S+) \| base64 -d > {re.escape(target)}\n", command)
    assert match is not None, f"{target} not written"
    return base64.b64decode(match.group(1)).decode()


class TestInstall:
    """Tests for installing the preview script and settings on the running host."""

    def test_should_send_a_shell_script(self, sent: str, tmp_path: Path) -> None:
        assert (tmp_path / "document").read_text() == "AWS-RunShellScript\n"

    def test_should_write_the_applied_settings(self, sent: str) -> None:
        assert decoded(sent, "/etc/synnax-preview.env") == HOST_ENV

    def test_should_send_nothing_when_the_applied_settings_lack_one(
        self, tmp_path: Path
    ) -> None:
        stale = HOST_ENV.replace("PREVIEW_DEVICES_MEMORY=640m\n", "")
        result = install(tmp_path, stale)
        assert result.returncode == 1
        assert "lacks PREVIEW_DEVICES_MEMORY" in result.stderr
        assert "terraform apply" in result.stderr
        assert not (tmp_path / "parameters").exists()

    def test_should_send_nothing_when_a_setting_is_empty(self, tmp_path: Path) -> None:
        empty = HOST_ENV.replace("PREVIEW_MAX=25\n", "PREVIEW_MAX=\n")
        result = install(tmp_path, empty)
        assert result.returncode == 1
        assert "lacks PREVIEW_MAX" in result.stderr
        assert not (tmp_path / "parameters").exists()

    def test_should_write_this_checkouts_script(self, sent: str) -> None:
        script = decoded(sent, "/usr/local/bin/preview.new")
        assert script == (DEPLOY / "preview.sh").read_text()

    def test_should_check_the_script_before_replacing_the_old_one(
        self, sent: str
    ) -> None:
        lines = sent.splitlines()
        assert lines[0] == "set -e"
        check = lines.index("bash -n /usr/local/bin/preview.new")
        swap = lines.index("mv /usr/local/bin/preview.new /usr/local/bin/preview")
        assert check < swap

    def test_should_upgrade_and_smoke_test_the_host(self, sent: str) -> None:
        lines = sent.splitlines()
        swap = lines.index("mv /usr/local/bin/preview.new /usr/local/bin/preview")
        assert lines[swap + 1 : swap + 4] == [
            "/usr/local/bin/preview upgrade",
            "/usr/local/bin/preview mark 1 none 0",
            "/usr/local/bin/preview down 1",
        ]

    def test_should_restart_the_agent_last_and_later(self, sent: str) -> None:
        assert sent.splitlines()[-1] == (
            "systemd-run --on-active=10 systemctl restart amazon-ssm-agent > /dev/null"
        )
