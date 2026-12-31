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
import shutil
import subprocess
import sys
import zipfile
from pathlib import Path
from types import SimpleNamespace

import pytest

import launch
from launch import COMPLETE, KEPT, environment

FOLDER = Path(__file__).resolve().parents[1]
# A uv that is killed during a sync: it leaves a RECORD file that ends in half a line.
KILLED_UV = """#!/bin/sh
case "$*" in *--no-project*) exec '{uv}' "$@" ;; esac
'{uv}' "$@"
for record in "$UV_PROJECT_ENVIRONMENT"/lib/*/*/*.dist-info/RECORD; do
    echo half >> "$record"
done
exit 137
"""


def start_command(unit: str, home: Path) -> list[str]:
    """The command that a systemd unit of agent_install.sh starts, installed in home."""
    script = (FOLDER / "agent_install.sh").read_text().replace("\\\\\n", "")
    found = re.search(
        rf"system/{unit}\.service << EOF.*?^ExecStart=(.*?)$",
        script,
        re.DOTALL | re.MULTILINE,
    )
    assert found is not None
    return found[1].replace("$dir", str(home)).replace("$flags", "--flag").split()


class Install:
    """An install of the agent whose scripts print the version of their only
    dependency, a local package, and their arguments."""

    def __init__(self, home: Path) -> None:
        self.home = home
        home.mkdir()
        uv = shutil.which("uv")
        assert uv is not None
        self.uv = uv
        self.restore_uv()
        shutil.copy(FOLDER / "launch.py", home)
        for script in ("agent_boot.py", "security_updates.py"):
            (home / script).write_text(
                "import sys\nimport demo\nprint(demo.VERSION, *sys.argv[1:])\n"
            )
        self.env = {
            **{k: v for k, v in os.environ.items() if k != "VIRTUAL_ENV"},
            "UV_CACHE_DIR": str(home / "uv-cache"),
            "UV_OFFLINE": "1",
        }

    def restore_uv(self) -> None:
        (self.home / "uv").unlink(missing_ok=True)
        (self.home / "uv").symlink_to(self.uv)

    def kill_uv(self) -> None:
        (self.home / "uv").unlink()
        (self.home / "uv").write_text(KILLED_UV.format(uv=self.uv))
        (self.home / "uv").chmod(0o755)

    def pin(self, version: str) -> None:
        """Installs the project files of a commit that pins version."""
        info = f"demo-{version}.dist-info"
        wheel = self.home / f"demo-{version}-py3-none-any.whl"
        with zipfile.ZipFile(wheel, "w") as z:
            z.writestr("demo.py", f"VERSION = '{version}'\n")
            z.writestr(
                f"{info}/METADATA",
                f"Metadata-Version: 2.1\nName: demo\nVersion: {version}\n",
            )
            z.writestr(
                f"{info}/WHEEL",
                "Wheel-Version: 1.0\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
            )
            z.writestr(
                f"{info}/RECORD",
                f"demo.py,,\n{info}/METADATA,,\n{info}/WHEEL,,\n{info}/RECORD,,\n",
            )
        (self.home / "pyproject.toml").write_text(
            "[project]\nname = 'agent'\nversion = '0'\nrequires-python = '>=3.12'\n"
            f"dependencies = ['demo=={version}']\n"
            "[tool.uv]\npackage = false\nno-index = true\nfind-links = ['.']\n"
        )
        subprocess.run(
            [self.uv, "lock", "--quiet", "--project", str(self.home)],
            env=self.env,
            check=True,
        )

    def start(self, unit: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            start_command(unit, self.home),
            env=self.env,
            cwd=self.home,
            capture_output=True,
            text=True,
            check=False,
        )


@pytest.fixture
def install(tmp_path: Path) -> Install:
    return Install(tmp_path / "agent")


class TestStart:
    """Tests for the start commands of the services on an Ubuntu runner."""

    @pytest.mark.parametrize(
        ("unit", "arguments"), [("runner-agent", " --flag"), ("runner-updates", "")]
    )
    def test_should_start_after_an_interrupted_install(
        self, install: Install, unit: str, arguments: str
    ) -> None:
        install.pin("1")
        result = install.start(unit)
        assert result.stdout == f"1{arguments}\n", result.stderr
        install.pin("2")
        install.kill_uv()
        assert install.start(unit).returncode != 0
        install.restore_uv()
        result = install.start(unit)
        assert result.stdout == f"2{arguments}\n", result.stderr

    def test_should_start_beside_a_damaged_environment_of_an_older_install(
        self, install: Install
    ) -> None:
        """The older installs share one .venv, which a kill can leave in any state."""
        (install.home / ".venv/bin").mkdir(parents=True)
        (install.home / ".venv/pyvenv.cfg").write_text("home = /missing\n")
        (install.home / ".venv/bin/python").symlink_to("/missing/python")
        install.pin("1")
        result = install.start("runner-agent")
        assert result.stdout == "1 --flag\n", result.stderr

    def test_should_install_nothing_when_the_environment_is_complete(
        self, install: Install
    ) -> None:
        install.pin("1")
        assert install.start("runner-agent").returncode == 0
        install.kill_uv()
        result = install.start("runner-agent")
        assert result.stdout == "1 --flag\n", result.stderr

    def test_should_start_the_agent_through_launch_on_windows(self) -> None:
        script = (FOLDER / "agent_install.ps1").read_text()
        assert "run --no-project " in script
        assert "--isolated launch.py agent_boot.py --host" in script
        assert "'launch.py'" in script


class Uv:
    """Stands in for uv and Python: records each command and the folder it syncs."""

    def __init__(self) -> None:
        self.commands: list[list[str]] = []
        self.synced: list[Path] = []

    def run(
        self, command: list[str], *, check: bool, env: dict[str, str] | None = None
    ) -> SimpleNamespace:
        self.commands.append(command)
        if env is not None:
            self.synced.append(Path(env["UV_PROJECT_ENVIRONMENT"]))
        return SimpleNamespace(returncode=3)


@pytest.fixture
def uv(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Uv:
    """A runner with its files in tmp_path."""
    uv = Uv()
    (tmp_path / "pyproject.toml").write_text("project")
    (tmp_path / "uv.lock").write_text("lock")
    monkeypatch.setattr(launch, "__file__", str(tmp_path / "launch.py"))
    monkeypatch.setattr(launch.subprocess, "run", uv.run)
    return uv


class TestEnvironment:
    """Tests for the choice of the environment."""

    def test_should_go_back_to_the_environment_of_earlier_files(
        self, uv: Uv, tmp_path: Path
    ) -> None:
        first = environment(tmp_path)
        (tmp_path / "uv.lock").write_text("other")
        assert environment(tmp_path) != first
        (tmp_path / "uv.lock").write_text("lock")
        assert environment(tmp_path) == first
        assert len(uv.synced) == 2

    def test_should_keep_the_newest_environments(self, uv: Uv, tmp_path: Path) -> None:
        for i in range(KEPT + 1):
            (tmp_path / "uv.lock").write_text(str(i))
            env = environment(tmp_path)
            os.utime(env, (i, i))
        (tmp_path / "uv.lock").write_text("new")
        newest = environment(tmp_path)
        assert set((tmp_path / "envs").iterdir()) == {newest, *uv.synced[-KEPT:]}


class TestMain:
    """Tests for the start of a script."""

    def test_should_return_the_exit_code_of_the_script_on_windows(
        self, uv: Uv, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        argv = ["launch.py", "agent.py", "--secure"]
        windows = SimpleNamespace(platform="win32", argv=argv, exit=sys.exit)
        monkeypatch.setattr(launch, "sys", windows)
        with pytest.raises(SystemExit) as exited:
            launch.main()
        assert exited.value.code == 3
        assert uv.commands[0][0] == str(tmp_path / "uv.exe")
        python = str(uv.synced[0] / "Scripts" / "python.exe")
        assert uv.commands[1] == [python, "agent.py", "--secure"]

    def test_should_become_the_script_on_linux(
        self, uv: Uv, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        ran: list[tuple[str, list[str]]] = []
        argv = ["launch.py", "agent.py", "--secure"]
        monkeypatch.setattr(launch, "sys", SimpleNamespace(platform="linux", argv=argv))
        monkeypatch.setattr(launch.os, "execv", lambda *a: ran.append(a))
        launch.main()
        python = str(uv.synced[0] / "bin" / "python")
        assert ran == [(python, [python, "agent.py", "--secure"])]
        assert (uv.synced[0] / COMPLETE).exists()
