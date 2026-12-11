#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import re
import subprocess
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[3] / "infra" / "agent-runner" / "seat.sh"
ACCOUNT = re.search(r"^account=(\d+)$", SCRIPT.read_text(), re.MULTILINE)
TOKEN = "sk-ant-oat01-abc_DEF-123"

# Records each call. sts answers with $ACCOUNT, or fails when it is empty, as a
# signed-out CLI does. Every other call fails, as a missing secret does.
AWS = """#!/usr/bin/env bash
echo "$*" >> "$CALLS"
if [ "$1" = sts ]; then
    [ -n "$ACCOUNT" ] || exit 255
    echo "$ACCOUNT"
    exit 0
fi
[ "$2" = describe-secret ] && exit 255
exit 0
"""

# Records each call, and serves seat host-agent-1 in $STATE: an instance with two
# runners that SSM reaches, and on which each command succeeds.
REGISTER_AWS = """#!/usr/bin/env bash
echo "$*" >> "$CALLS"
case "$1 $2" in
    "sts get-caller-identity") echo "$ACCOUNT" ;;
    "ec2 describe-instances") printf 'i-1\t%s\tclaude\tagent\t2\n' "$STATE" ;;
    "ssm describe-instance-information") echo Online ;;
    "ssm send-command") echo command-1 ;;
    "ssm get-command-invocation") echo Success ;;
esac
"""
GH = """#!/usr/bin/env bash
echo token
"""


def run(
    tmp_path: Path,
    *args: str,
    account: str,
    stdin: str = "",
    aws_stub: str = AWS,
    state: str = "",
) -> tuple[int, str]:
    """Runs seat.sh with a stub aws and gh, and returns its exit code and stderr."""
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    for name, stub in (("aws", aws_stub), ("gh", GH)):
        path = bin_dir / name
        path.write_text(stub)
        path.chmod(0o755)
    calls = tmp_path / "calls"
    calls.touch()
    result = subprocess.run(
        ["bash", str(SCRIPT), *args],
        env={
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "CALLS": str(calls),
            "ACCOUNT": account,
            "STATE": state,
        },
        input=stdin,
        capture_output=True,
        text=True,
    )
    return result.returncode, result.stderr


def calls(tmp_path: Path) -> list[str]:
    return (tmp_path / "calls").read_text().splitlines()


def runner_account() -> str:
    assert ACCOUNT is not None
    return ACCOUNT.group(1)


def test_should_stop_before_any_write_in_another_account(tmp_path: Path) -> None:
    code, err = run(tmp_path, "token", "login-ada", account="111122223333", stdin=TOKEN)
    assert code == 1
    assert "Signed in to account 111122223333" in err
    assert runner_account() in err
    assert calls(tmp_path) == ["sts get-caller-identity --query Account --output text"]


def test_should_stop_when_not_signed_in(tmp_path: Path) -> None:
    code, err = run(tmp_path, "register", "host-agent-1", account="")
    assert code == 1
    assert "Not signed in to AWS" in err
    assert len(calls(tmp_path)) == 1


def test_should_refuse_a_login_name_without_the_prefix(tmp_path: Path) -> None:
    code, err = run(
        tmp_path, "token", "claude-1", account=runner_account(), stdin=TOKEN
    )
    assert code == 1
    assert "login-<account>" in err
    assert len(calls(tmp_path)) == 1


def test_should_store_a_new_login_in_the_runner_account(tmp_path: Path) -> None:
    code, err = run(
        tmp_path, "token", "login-ada", account=runner_account(), stdin=TOKEN
    )
    assert code == 0, err
    created = [c for c in calls(tmp_path) if c.startswith("secretsmanager create")]
    assert len(created) == 1
    assert "--name synnax-agents/logins/login-ada" in created[0]
    assert TOKEN not in created[0]


def register(tmp_path: Path, state: str) -> str:
    """Registers seat host-agent-1 in state, and returns the aws calls."""
    code, err = run(
        tmp_path,
        "register",
        "host-agent-1",
        account=runner_account(),
        aws_stub=REGISTER_AWS,
        state=state,
    )
    assert code == 0, err
    return (tmp_path / "calls").read_text()


def test_should_stop_a_seat_it_started_with_its_runners_stopped(
    tmp_path: Path,
) -> None:
    """Should leave the seat stopped, so the controller starts it on a login."""
    out = register(tmp_path, "stopped")
    assert "ec2 start-instances --instance-ids i-1" in out
    assert "./svc.sh stop" in out
    assert "./svc.sh start" not in out
    assert "ec2 stop-instances --instance-ids i-1" in out


def test_should_leave_a_running_seat_running(tmp_path: Path) -> None:
    """Should keep the login that the controller gave the seat, and its jobs."""
    out = register(tmp_path, "running")
    assert "./svc.sh start" in out
    assert "stop-instances" not in out
