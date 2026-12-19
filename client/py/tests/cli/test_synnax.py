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
import runpy
import signal
import socket
import subprocess
import sys
from pathlib import Path

import pytest

import synnax as sy
from synnax.cli import parser, synnax as cli_synnax
from synnax.version import VERSION

_RUN_SY = "from synnax.cli.synnax import synnax; synnax()"


def sy_env(home: Path) -> dict[str, str]:
    return {
        **os.environ,
        "HOME": str(home),
        "USERPROFILE": str(home),
        "APPDATA": str(home / "AppData" / "Roaming"),
        "LOCALAPPDATA": str(home / "AppData" / "Local"),
        "XDG_CONFIG_HOME": str(home / ".config"),
        "PYTHON_KEYRING_BACKEND": "keyring.backends.null.Keyring",
    }


def run_sy(*args: str, home: Path, input: str = "") -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, "-c", _RUN_SY, *args],
        input=input,
        capture_output=True,
        text=True,
        env=sy_env(home),
        timeout=60,
    )


@pytest.mark.cli
class TestCommand:
    def test_requires_a_command(self) -> None:
        """Should exit with a usage error when no command is given."""
        with pytest.raises(SystemExit) as exc:
            parser().parse_args([])
        assert exc.value.code == 2

    def test_lists_login(self) -> None:
        """Should list login as a command."""
        assert "login" in parser().format_help()

    def test_lists_logout(self) -> None:
        """Should list logout as a command."""
        assert "logout" in parser().format_help()

    def test_prints_the_version(self, capsys: pytest.CaptureFixture[str]) -> None:
        """Should print the version of the installed client and exit with 0."""
        with pytest.raises(SystemExit) as exc:
            parser().parse_args(["--version"])
        assert exc.value.code == 0
        assert capsys.readouterr().out == f"synnax {VERSION}\n"

    def test_version_is_the_built_version(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should print the version that the build writes into synnax.version."""
        monkeypatch.setattr(cli_synnax, "VERSION", "9.8.7")
        with pytest.raises(SystemExit) as exc:
            parser().parse_args(["--version"])
        assert exc.value.code == 0
        assert capsys.readouterr().out == "synnax 9.8.7\n"

    def test_runs_as_a_module(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should run the sy command through python -m synnax."""
        monkeypatch.setattr(sys, "argv", ["synnax", "--version"])
        with pytest.raises(SystemExit) as exc:
            runpy.run_module("synnax", run_name="__main__")
        assert exc.value.code == 0
        assert capsys.readouterr().out == f"synnax {VERSION}\n"

    def test_python_m_synnax(self, tmp_path: Path) -> None:
        """Should run the sy command in a new interpreter with python -m synnax."""
        result = subprocess.run(
            [sys.executable, "-m", "synnax", "logout"],
            capture_output=True,
            text=True,
            env=sy_env(tmp_path),
            timeout=60,
        )
        assert result.returncode == 0
        assert result.stdout == "No Core is saved. Nothing to log out of.\n"

    def test_logout_rejects_arguments(self, tmp_path: Path) -> None:
        """Should exit with a usage error when logout gets an argument."""
        result = run_sy("logout", "extra", home=tmp_path)
        assert result.returncode == 2
        assert "unrecognized arguments: extra" in result.stderr

    def test_logout_fails_on_an_unreadable_config(self, tmp_path: Path) -> None:
        """Should exit with 1 and one line when the config file cannot be read."""
        config = tmp_path / ".synnax" / "config.json"
        config.mkdir(parents=True)
        result = run_sy("logout", home=tmp_path)
        assert result.returncode == 1
        assert "Traceback" not in result.stderr
        assert str(config) in result.stderr.strip().splitlines()[-1]

    def test_login_fails_without_input(self, tmp_path: Path) -> None:
        """Should exit non-zero with one line and no traceback when input ends."""
        result = run_sy("login", home=tmp_path)
        assert result.returncode == 1
        assert "Traceback" not in result.stderr
        assert result.stderr.strip().splitlines()[-1] == (
            'No answer to "Host". Cancelled. To log in from a script, give --host and '
            "--api-key-stdin."
        )

    def test_login_fails_without_an_answer_to_a_missing_flag(
        self, tmp_path: Path
    ) -> None:
        """Should name the first value that neither a flag nor the input gives."""
        result = run_sy(
            "login", "--host", "h", "--port", "1", "--insecure", home=tmp_path
        )
        assert result.returncode == 1
        assert result.stderr.strip().startswith('No answer to "Username". Cancelled.')

    @pytest.mark.parametrize(
        ("args", "message"),
        [
            (["--api-key-stdin"], "--api-key-stdin requires --host"),
            (["--api-key-stdin", "--host", ""], "--api-key-stdin requires --host"),
            (["--port", "abc"], "argument --port: 'abc' is not a port from 1 to 65535"),
            (["--port", "0"], "argument --port: '0' is not a port from 1 to 65535"),
            (["--insecure", "--ca-cert", "ca.crt"], "not allowed with argument"),
            (["--host", "h", "--api-key", "syk_k"], "unrecognized arguments"),
        ],
    )
    def test_login_rejects_bad_usage(
        self, tmp_path: Path, args: list[str], message: str
    ) -> None:
        """Should exit with 2 and name the flag that is wrong."""
        result = run_sy("login", *args, home=tmp_path, input="syk_k\n")
        assert result.returncode == 2
        assert message in result.stderr

    def test_login_fails_on_an_empty_key(self, tmp_path: Path) -> None:
        """Should exit with 1 when standard input holds no API key."""
        result = run_sy(
            "login", "--host", "h", "--api-key-stdin", home=tmp_path, input="\n"
        )
        assert result.returncode == 1
        assert result.stdout == ""
        assert result.stderr == "No API key on standard input.\n"

    def test_login_with_a_piped_key(
        self,
        tmp_path: Path,
        login_info: tuple[str, int, str, str],
        fresh_client: sy.Synnax,
    ) -> None:
        """Should ask nothing, save the address, and never print or store the key
        outside the keychain."""
        host, port, _, _ = login_info
        token, key = fresh_client.auth.api_keys.create("piped")
        args = ("--host", host, "--port", str(port), "--insecure", "--api-key-stdin")
        result = run_sy("login", *args, home=tmp_path, input=f"{token}\n")
        fresh_client.auth.api_keys.delete(key.key)
        assert result.returncode == 0, result.stderr
        assert result.stdout.startswith("Connection successful!\n")
        assert token not in result.stdout + result.stderr
        [config] = tmp_path.rglob("config.json")
        text = config.read_text(encoding="utf-8")
        assert token not in text
        saved = json.loads(text)["clusters"]["default"]
        assert (saved["options"]["host"], saved["options"]["port"]) == (host, port)
        assert saved["options"]["insecure"] is True

    def test_login_fails_on_an_unreadable_config(self, tmp_path: Path) -> None:
        """Should exit with 1 and one line when the config file cannot be read."""
        config = tmp_path / ".synnax" / "config.json"
        config.mkdir(parents=True)
        result = run_sy("login", home=tmp_path)
        assert result.returncode == 1
        assert "Traceback" not in result.stderr
        assert str(config) in result.stderr.strip().splitlines()[-1]

    def test_login_fails_when_core_is_unreachable(self, tmp_path: Path) -> None:
        """Should exit with 1 and one line when no Core listens at the address."""
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        result = run_sy(
            "login", home=tmp_path, input=f"127.0.0.1\n{port}\nsynnax\nsecret\ny\n"
        )
        assert result.returncode == 1
        assert "Traceback" not in result.stderr
        line = result.stderr.strip().splitlines()[-1]
        assert line.startswith(f"Cannot reach Core at 127.0.0.1:{port}: ")
        assert line.count("Cannot reach Core") == 1

    @pytest.mark.skipif(sys.platform == "win32", reason="SIGINT needs a POSIX signal")
    def test_login_exits_130_on_interrupt(self, tmp_path: Path) -> None:
        """Should exit with 130 and no traceback when the user presses Ctrl+C."""
        with subprocess.Popen(
            [sys.executable, "-c", _RUN_SY, "login"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=sy_env(tmp_path),
        ) as proc:
            assert proc.stdout is not None
            assert proc.stderr is not None
            # The first prompt line shows that the command waits for input.
            proc.stdout.readline()
            # stdin stays open until the exit, or the command can read end of input
            # before it handles the signal. A SIGINT that lands before input() starts
            # its read only sets a flag, and the read then blocks, so it is sent again
            # until the command exits, as a user presses Ctrl+C again. The long gap
            # keeps a second SIGINT away from a slow exit.
            for _ in range(12):
                proc.send_signal(signal.SIGINT)
                try:
                    proc.wait(timeout=5)
                    break
                except subprocess.TimeoutExpired:
                    continue
            else:
                proc.kill()
                proc.wait()
            stderr = proc.stderr.read()
        assert proc.returncode == 130
        assert "Traceback" not in stderr
