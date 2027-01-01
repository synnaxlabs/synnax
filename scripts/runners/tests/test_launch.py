#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# cspell:words purelib pyvenv

import fcntl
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
from agent_deploy import STOP_WINDOWS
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
    """The command that a systemd unit of an Ubuntu runner starts, installed in home."""
    script = (FOLDER / "agent_install.sh").read_text().replace("\\\\\n", "")
    if unit == "runner-updates":
        # updates_install.sh writes the unit, with the command that it gets.
        assert 'bash "$staging/updates_install.sh" "$updates"\n' in script
        install = (FOLDER / "updates_install.sh").read_text()
        assert "\ncommand=$1\n" in install
        assert "\nExecStart=$command\n" in install
        command = "".join(re.findall(r'^ +updates\+?="(.*)"$', script, re.MULTILINE))
    else:
        found = re.search(
            rf"system/{unit}\.service << EOF.*?^ExecStart=(.*?)$",
            script,
            re.DOTALL | re.MULTILINE,
        )
        assert found is not None
        command = found[1]
    return command.replace("$dir", str(home)).replace("$flags", "--flag").split()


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
        # CI sets UV_LOCKED, which refuses a new lock file.
        self.env = {
            **{
                k: v
                for k, v in os.environ.items()
                if k != "VIRTUAL_ENV"
                and (not k.startswith("UV_") or k.startswith("UV_PYTHON"))
            },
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


# A uv that installs one package and Python.
SMALL_UV = """#!/bin/sh
mkdir -p "$UV_PROJECT_ENVIRONMENT/bin" "$UV_PROJECT_ENVIRONMENT/lib"
touch "$UV_PROJECT_ENVIRONMENT/bin/python" "$UV_PROJECT_ENVIRONMENT/lib/package"
"""
# Builds the environment, and dies as by a SIGKILL before the file operation with the
# given number.
KILLED_LAUNCH = """
import os, sys
from pathlib import Path
import launch
OPERATIONS = "open os.mkdir os.remove os.rmdir os.utime subprocess.Popen".split()
home, left = Path(sys.argv[1]), int(sys.argv[2])
def count(event, args):
    global left
    if event in OPERATIONS:
        left -= 1
        if left < 0:
            os._exit(9)
sys.addaudithook(count)
launch.environment(home)
"""


class TestStop:
    """Tests for the pattern that finds the processes of the agent on Windows."""

    @pytest.mark.parametrize("source", ["agent_install.ps1", "agent_deploy.py"])
    @pytest.mark.parametrize(
        ("command", "stopped"),
        [
            (r"C:\runner-telemetry\uv.exe sync --project C:\runner-telemetry", True),
            (r"uv.exe run --no-project --isolated launch.py agent_boot.py", True),
            (r"python.exe C:\runner-telemetry\agent.py --secure", True),
            (r"uv.exe sync --project C:\actions-runner\_work\synnax", False),
            (r"python.exe -m pytest test_agent.py", False),
        ],
    )
    def test_should_find_the_agent_and_its_install_only(
        self, source: str, command: str, stopped: bool
    ) -> None:
        text = (
            "\n".join(STOP_WINDOWS)
            if source == "agent_deploy.py"
            else (FOLDER / source).read_text()
        )
        found = re.search(r"^\$agent = '(.*)'$", text, re.MULTILINE)
        assert found is not None
        assert bool(re.search(found[1], command)) is stopped


class Uv:
    """Stands in for uv and Python: records each command and the folder it syncs. A
    sync raises fault when it is set."""

    def __init__(self) -> None:
        self.commands: list[list[str]] = []
        self.synced: list[Path] = []
        self.fault: BaseException | None = None

    def run(
        self, command: list[str], *, check: bool, env: dict[str, str] | None = None
    ) -> SimpleNamespace:
        self.commands.append(command)
        if env is not None:
            self.synced.append(Path(env["UV_PROJECT_ENVIRONMENT"]))
            if self.fault is not None:
                raise self.fault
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
        for i in range(KEPT):
            (tmp_path / "uv.lock").write_text(str(i))
            os.utime(environment(tmp_path) / COMPLETE, (i, i))
        # A start uses the oldest one again, so the second one is the oldest now.
        (tmp_path / "uv.lock").write_text("0")
        environment(tmp_path)
        (tmp_path / "uv.lock").write_text("new")
        environment(tmp_path)
        assert set((tmp_path / "envs").iterdir()) == {uv.synced[0], *uv.synced[2:]}

    def test_should_not_mark_an_environment_that_a_cleanup_removes(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        marker = tmp_path / "old" / COMPLETE
        marker.parent.mkdir()
        marker.touch()
        utime = os.utime

        def remove_first(path: Path, times: None = None) -> None:
            marker.unlink()
            utime(path, times)

        monkeypatch.setattr(launch.os, "utime", remove_first)
        assert launch.find(tmp_path, "old") is None
        assert not marker.exists()

    def test_should_leave_no_folder_when_uv_fails(self, uv: Uv, tmp_path: Path) -> None:
        uv.fault = subprocess.CalledProcessError(2, "uv")
        for _ in range(3):
            with pytest.raises(subprocess.CalledProcessError):
                environment(tmp_path)
        assert len(uv.synced) == 3
        assert list((tmp_path / "envs").iterdir()) == []

    def test_should_remove_the_folders_of_killed_installs(
        self, uv: Uv, tmp_path: Path
    ) -> None:
        for name in ("1-killed", "2-killed"):
            (tmp_path / "envs" / name / "lib").mkdir(parents=True)
        env = environment(tmp_path)
        assert list((tmp_path / "envs").iterdir()) == [env]

    def test_should_use_the_environment_that_another_start_built_meanwhile(
        self, uv: Uv, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        env = environment(tmp_path)
        (env / COMPLETE).unlink()

        def wait(file: object, operation: int) -> None:
            assert operation == fcntl.LOCK_EX
            (env / COMPLETE).touch()

        monkeypatch.setattr(launch.fcntl, "flock", wait)
        assert environment(tmp_path) == env
        assert len(uv.synced) == 1

    def test_should_hold_the_lock_during_an_install(
        self, uv: Uv, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        held = []

        def run(*args: object, **kwargs: object) -> None:
            with (tmp_path / "envs.lock").open("a") as f:
                try:
                    fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    held.append(True)

        monkeypatch.setattr(launch.subprocess, "run", run)
        environment(tmp_path)
        assert held == [True]

    def test_should_recover_from_a_kill_before_each_file_operation(
        self, tmp_path: Path
    ) -> None:
        start = tmp_path / "start"
        start.mkdir()
        (start / "pyproject.toml").write_text("project")
        (start / "uv").write_text(SMALL_UV)
        (start / "uv").chmod(0o755)
        locks = [str(i) for i in range(KEPT + 1)]
        for i, lock in enumerate(locks[:-1]):
            (start / "uv.lock").write_text(lock)
            os.utime(environment(start) / COMPLETE, (i, i))
        (start / "envs/killed/lib").mkdir(parents=True)
        (start / "uv.lock").write_text(locks[-1])
        operation = 0
        while True:
            home = tmp_path / str(operation)
            shutil.copytree(start, home)
            killed = subprocess.run(
                [sys.executable, "-c", KILLED_LAUNCH, str(home), str(operation)],
                env={**os.environ, "PYTHONPATH": str(FOLDER)},
                check=False,
            )
            # Every version, since the undo of a deploy goes back to an older one.
            for lock in reversed(locks):
                (home / "uv.lock").write_text(lock)
                env = environment(home)
                assert (env / "bin/python").exists(), operation
                assert (env / "lib/package").exists(), operation
            assert all((e / COMPLETE).exists() for e in (home / "envs").iterdir())
            if killed.returncode == 0:
                break
            assert killed.returncode == 9
            operation += 1
        assert operation > 10


class TestMain:
    """Tests for the start of a script."""

    def test_should_return_the_exit_code_of_the_script_on_windows(
        self, uv: Uv, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        argv = ["launch.py", "agent.py", "--secure"]
        windows = SimpleNamespace(platform="win32", argv=argv, exit=sys.exit)
        monkeypatch.setattr(launch, "sys", windows)
        tries = []

        def lock(descriptor: int, mode: int, size: int) -> None:
            tries.append((mode, size))
            if len(tries) == 1:
                raise OSError("Resource deadlock avoided")

        msvcrt = SimpleNamespace(LK_LOCK=1, locking=lock)
        monkeypatch.setattr(launch, "msvcrt", msvcrt, raising=False)
        with pytest.raises(SystemExit) as exited:
            launch.main()
        assert exited.value.code == 3
        # The first try ended while another start held the lock.
        assert tries == [(1, 1), (1, 1)]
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
