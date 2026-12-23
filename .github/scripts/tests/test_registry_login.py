#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

GITHUB = Path(__file__).resolve().parents[2]
SCRIPT = GITHUB / "scripts" / "registry_login.sh"
TOKEN = "s3cret-token"
DENIED = 'Get "https://ghcr.io/v2/": denied: denied'
WRONG = (
    'Get "https://registry-1.docker.io/v2/": unauthorized: incorrect username or'
    " password"
)

# Logs its arguments and the password from stdin. It prints $ERROR and fails while the
# fails file holds a count above zero, and counts it down.
DOCKER = """#!/usr/bin/env bash
echo "docker $*" >> "$LOG"
cat >> "$PASSWORDS"
fails=$(< "$FAILS")
if [ "$fails" -gt 0 ]; then
    echo $((fails - 1)) > "$FAILS"
    echo "$ERROR" >&2
    exit 1
fi
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""


class Host:
    """A host with a fake Docker, whose first logins fail with an error."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self.bin = write_stubs(path / "bin", {"docker": DOCKER, "sleep": SLEEP})

    def login(
        self,
        *args: str,
        fails: int = 0,
        error: str = DENIED,
        token: str = TOKEN,
    ) -> subprocess.CompletedProcess[str]:
        (self.path / "fails").write_text(str(fails))
        env = stub_env(
            self.bin,
            LOG=str(self.path / "log"),
            PASSWORDS=str(self.path / "passwords"),
            FAILS=str(self.path / "fails"),
            ERROR=error,
            TOKEN=token,
        )
        return subprocess.run(
            [str(SCRIPT), *args], env=env, capture_output=True, text=True
        )

    def calls(self) -> list[str]:
        log = self.path / "log"
        return log.read_text().splitlines() if log.exists() else []


@pytest.fixture
def host(tmp_path: Path) -> Host:
    return Host(tmp_path)


LOGIN = "docker login ghcr.io --username bot --password-stdin"


class TestRegistryLogin:
    """Tests for logging in to a registry with retries."""

    def test_should_log_in_once_with_the_token_on_stdin(self, host: Host) -> None:
        result = host.login("ghcr.io", "bot")
        assert result.returncode == 0, result.stderr
        assert host.calls() == [LOGIN]
        assert (host.path / "passwords").read_text().strip() == TOKEN

    def test_should_retry_with_a_growing_wait(self, host: Host) -> None:
        result = host.login("ghcr.io", "bot", fails=2)
        assert result.returncode == 0, result.stderr
        assert host.calls() == [LOGIN, "sleep 10", LOGIN, "sleep 20", LOGIN]

    def test_should_fail_with_the_answer_of_the_registry_after_five_attempts(
        self, host: Host
    ) -> None:
        result = host.login("ghcr.io", "bot", fails=5)
        assert result.returncode == 1
        assert host.calls().count(LOGIN) == 5
        assert host.calls()[-1] == LOGIN
        assert DENIED in result.stderr
        assert "::error::Could not log in to ghcr.io after 5 attempts" in result.stdout

    def test_should_fail_at_once_on_a_password_that_docker_hub_rejects(
        self, host: Host
    ) -> None:
        result = host.login("docker.io", "bot", fails=5, error=WRONG)
        assert result.returncode == 1
        assert len(host.calls()) == 1
        assert WRONG in result.stderr
        assert "::error::docker.io rejected the username or password" in result.stdout

    @pytest.mark.parametrize("fails", [0, 5])
    def test_should_never_print_the_token(self, host: Host, fails: int) -> None:
        result = host.login("ghcr.io", "bot", fails=fails)
        assert TOKEN not in result.stdout + result.stderr
        assert not any(TOKEN in call for call in host.calls())

    @pytest.mark.parametrize(("username", "token"), [("", TOKEN), ("bot", "")])
    def test_should_name_a_missing_credential(
        self, host: Host, username: str, token: str
    ) -> None:
        result = host.login("docker.io", username, token=token)
        assert result.returncode == 2
        assert "::error::The login to docker.io has no username" in result.stdout
        assert host.calls() == []

    def test_should_require_a_registry_and_a_username(self, host: Host) -> None:
        assert host.login("ghcr.io").returncode == 2
        assert host.calls() == []


class TestLogins:
    """Every login to a registry in CI has a retry."""

    def test_should_log_in_only_with_a_retry(self) -> None:
        """Should use registry_login.sh, or a loop that also pulls the image. The login
        action of Docker tries only once."""
        login = re.compile(r"docker login|docker/login-action@")
        found = {
            path.relative_to(GITHUB).as_posix()
            for folder in ("workflows", "actions", "scripts")
            for path in (GITHUB / folder).rglob("*")
            if path.suffix in (".yaml", ".sh") and login.search(path.read_text())
        }
        assert found == {
            "actions/start-service/action.yaml",
            "scripts/registry_login.sh",
            "workflows/bench.cpp.yaml",
        }
