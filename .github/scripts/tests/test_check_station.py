#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The outputs in this file were recorded on the stations."""

import json
import re
import subprocess
import sys
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

from check_station import (
    STATIONS,
    DefinitionError,
    Item,
    ReadError,
    Reading,
    Station,
    compare,
    main,
    parse,
    script,
    values,
)

SCRIPT = Path(__file__).resolve().parents[1] / "check_station.py"

LINUX = """
system = "linux"

[items.openssh]
read = "dpkg"
name = "openssh-server"
minimum = "1:9.6p1-3ubuntu13.20"

[items.chrony]
read = "dpkg"
name = "chrony"

[items.ni-daqmx]
read = "dpkg"
name = "ni-daqmx"
version = "26.8.1"

[items.igh-ethercat]
read = "next-kernel-module"
name = "ec_master"
version = "1.7.0"
"""
LINUX_OUTPUT = """\
openssh\tok\t1:9.6p1-3ubuntu13.20
chrony\tok\t4.5-1ubuntu4.2
ni-daqmx\tok\t26.8.1.49158-0+f6
igh-ethercat\tok\t1.7.0 unknown
done
"""
WINDOWS = """
system = "windows"

[items.os]
read = "os"
minimum = "26200.10248"

[items.windows-time-service]
read = "service"
name = "W32Time"
value = "Disabled"
"""
WINDOWS_OUTPUT = "os\tok\t26200.10248\r\nwindows-time-service\tok\tDisabled\r\ndone\r\n"


def report(station: Station, readings: dict[str, Reading]) -> tuple[int, list[str]]:
    """Returns the exit code of a comparison, and its text for each item."""
    results = compare(station, readings)
    return max(code for code, _ in results), [text for _, text in results]


def item(text: str) -> str:
    """Returns a Linux definition with one item that has the given fields."""
    return f'system = "linux"\n[items.a]\n{text}'


class TestReport:
    @pytest.mark.parametrize(
        ("definition", "output"), [(LINUX, LINUX_OUTPUT), (WINDOWS, WINDOWS_OUTPUT)]
    )
    def test_matches(self, definition: str, output: str) -> None:
        """Should pass a station that has what its definition states."""
        code, lines = report(parse(definition), values(output))
        assert code == 0
        assert all(": ok, " in line for line in lines)

    def test_missing_module(self) -> None:
        """Should report a next kernel that has no EtherCAT module, and only that."""
        output = LINUX_OUTPUT.replace("1.7.0 unknown", "")
        code, lines = report(parse(LINUX), values(output))
        assert code == 1
        assert [line for line in lines if ": ok, " not in line] == [
            "igh-ethercat: expected 1.7.0, found nothing"
        ]

    def test_every_difference(self) -> None:
        """Should report each item that differs, not only the first."""
        output = LINUX_OUTPUT.replace("26.8.1.", "25.8.1.").replace("13.20", "13.9")
        code, lines = report(parse(LINUX), values(output))
        assert code == 1
        assert lines[0] == (
            "openssh: expected at least 1:9.6p1-3ubuntu13.20, found 1:9.6p1-3ubuntu13.9"
        )
        assert lines[2] == "ni-daqmx: expected 26.8.1, found 25.8.1.49158-0+f6"

    @pytest.mark.parametrize(
        ("answer", "cause"),
        [
            ("chrony\terror\tPermission denied\n", "Permission denied"),
            ("chrony\terror\t\n", "the reader gave no cause"),
            ("", "the station gave no answer"),
        ],
    )
    def test_failed_read(self, answer: str, cause: str) -> None:
        """Should tell a failed read from a difference, and still report both."""
        output = LINUX_OUTPUT.replace("chrony\tok\t4.5-1ubuntu4.2\n", answer)
        code, lines = report(parse(LINUX), values(output.replace("1.7.0", "1.6.0")))
        assert code == 2
        assert lines[1] == f"chrony: could not read: {cause}"
        assert lines[3] == "igh-ethercat: expected 1.7.0, found 1.6.0 unknown"


class TestDifference:
    @pytest.mark.parametrize(
        ("version", "found", "same"),
        [
            ("26.8.1", "26.8.1.49158-0+f6", True),
            ("26.8.1", "26.8.10", False),
            ("26.8.1", "26.8.0", False),
            ("26.8.1", "126.8.1", False),
            ("5.5", "5.53", False),
            ("4.2.8p18a2", "4.2.8p18a2", True),
        ],
    )
    def test_version(self, version: str, found: str, same: bool) -> None:
        """Should accept only the version, as precise as it is written."""
        difference = Item(key="a", read="dpkg", version=version).difference(found)
        assert (difference is None) == same

    @pytest.mark.parametrize(
        ("minimum", "found", "same"),
        [
            ("10.4", "10.4.0", True),
            ("10.4", "9.6p1", False),
            ("2.338.2", "2.339.1", True),
            ("26200.10248", "26200.9999", False),
            ("1:9.6p1-3ubuntu13.20", "1:9.6p1-3ubuntu13.21", True),
            ("100 GB", "97 GB", False),
            ("100 GB", "1204 GB", True),
        ],
    )
    def test_minimum(self, minimum: str, found: str, same: bool) -> None:
        """Should compare the numbers of a minimum, not its text."""
        difference = Item(key="a", read="dpkg", minimum=minimum).difference(found)
        assert (difference is None) == same

    def test_value(self) -> None:
        """Should accept only the exact text of a setting."""
        setting = Item(key="a", read="power", value="100")
        assert setting.difference("100") is None
        assert setting.difference("5") == "expected 100, found 5"


class TestValues:
    @pytest.mark.parametrize("output", ["", LINUX_OUTPUT.removesuffix("done\n")])
    def test_stopped_output(self, output: str) -> None:
        """Should refuse an output that stops early, not report missing software."""
        with pytest.raises(ReadError, match="whole script"):
            values(output)


class TestParse:
    @pytest.mark.parametrize(
        ("text", "error"),
        [
            ('system = "beos"\n[items]', "a `system` of"),
            ('system = ["linux"]\n[items]', "a `system` of"),
            ('system = "linux"\nitems = 1', "`items` must be a table"),
            ('system = "linux', "Unterminated string"),
            (item('read = "rm"'), "`read` must be one of"),
            (item('read = "dpkg"\nname = "a"\ncommand = "ls"'), "command"),
            (item('read = "dpkg"'), "`name` does not fit"),
            (item('read = "os"\nname = "a"'), "`name` does not fit"),
            (item('read = "dpkg"\nname = "a\'; reboot"'), "not allowed"),
            (item('read = "dpkg"\nname = "--admindir=x"'), "not allowed"),
            (item('read = "sys"\nname = "../etc/shadow"'), "not allowed"),
            (item('read = "os"\nversion = 11.3'), "must be text"),
            (item('read = "os"\nversion = "1"\nminimum = "1"'), "set one of"),
            ('system = "linux"\n[items."a;b"]\nread = "os"', "lowercase letters"),
        ],
    )
    def test_refuses(self, text: str, error: str) -> None:
        """Should refuse a definition that it cannot read safely."""
        with pytest.raises(DefinitionError, match=error):
            parse(text)


OPKG = "4.2.8p17-r0.160"
KERNEL = "6.17.0-1019-realtime"
GRUB = 'set default="0"\n\tlinux\t/vmlinuz-6.17.0-1019-realtime ro\n'
"""The first entry of the GRUB menu on synnax-server-2."""


@pytest.mark.skipif(sys.platform == "win32", reason="needs sh")
class TestReaders:
    @staticmethod
    def read(
        folder: Path, read: str, name: str = "", system: str = "linux", **stubs: str
    ) -> Reading:
        """Returns the reading of one item, with stubs for the tools it calls."""
        text = f'system = "{system}"\nitems.a = {{ read = "{read}", name = "{name}" }}'
        tools = {
            tool.replace("_", "-"): f"#!/bin/sh\n{body}\n"
            for tool, body in stubs.items()
        }
        run = subprocess.run(
            ["sh", "-s"],
            input=script(parse(text)),
            env=stub_env(write_stubs(folder, tools)),
            capture_output=True,
            text=True,
        )
        return values(run.stdout)["a"]

    @pytest.mark.parametrize(
        ("read", "stubs", "reading"),
        [
            ("dpkg", {"dpkg_query": "echo installed 4.5-1"}, Reading("4.5-1")),
            ("dpkg", {"dpkg_query": "echo config-files 4.5-1"}, Reading()),
            ("dpkg", {"dpkg_query": "echo no packages found >&2; exit 1"}, Reading()),
            (
                "dpkg",
                {"dpkg_query": "echo Permission denied >&2; exit 2"},
                Reading(error="Permission denied"),
            ),
            ("opkg", {"opkg": "echo 'ntp - 4.2.8p17-r0.160 - Time'"}, Reading(OPKG)),
            ("opkg", {"opkg": "exit 0"}, Reading()),
            ("opkg", {"opkg": "echo no list >&2; exit 255"}, Reading(error="no list")),
            (
                "free-space",
                {"df": "echo Filesystem; echo /dev/sda5 861000000 1 158000000 80% /"},
                Reading("150 GB"),
            ),
            (
                "free-space",
                {"df": "echo no such disk >&2; exit 1"},
                Reading(error="no such disk"),
            ),
            ("unit", {"systemctl": "echo enabled"}, Reading("enabled")),
            ("unit", {"systemctl": "echo"}, Reading()),
            ("unit", {"systemctl": "echo no bus >&2; exit 1"}, Reading(error="no bus")),
        ],
    )
    def test_package(
        self, tmp_path: Path, read: str, stubs: dict[str, str], reading: Reading
    ) -> None:
        """Should tell software that is not installed from a tool that failed."""
        assert self.read(tmp_path, read, "ntp", **stubs) == reading

    def test_missing_tool(self, tmp_path: Path) -> None:
        """Should not call the software missing when its tool is missing."""
        reading = self.read(tmp_path, "opkg", "ntp")
        assert "opkg" in (reading.error or "")
        assert "not found" in (reading.error or "")

    @pytest.mark.parametrize(
        ("sudo", "modinfo", "reading"),
        [
            ("cat grub.cfg", 'echo "1.7.0 for $4"', Reading(f"1.7.0 for {KERNEL}")),
            (
                "cat grub.cfg",
                "echo 'modinfo: ERROR: Module ec_master not found.' >&2; exit 1",
                Reading(),
            ),
            (
                "cat grub.cfg",
                "echo Permission denied >&2; exit 1",
                Reading(error="Permission denied"),
            ),
            (
                "echo sudo: a password is required >&2; exit 1",
                "",
                Reading(error="sudo: a password is required"),
            ),
            (
                "echo 'set default=saved'",
                "",
                Reading(error="GRUB does not start its first entry by default"),
            ),
            (
                "echo 'set default=\"0\"'",
                "",
                Reading(error="grub.cfg names no kernel"),
            ),
        ],
    )
    def test_next_kernel_module(
        self, tmp_path: Path, sudo: str, modinfo: str, reading: Reading
    ) -> None:
        """Should report a missing module only when it knows the next kernel."""
        config = tmp_path / "grub.cfg"
        config.write_text(GRUB)
        sudo = sudo.replace("grub.cfg", f"'{config}'") if "cat" in sudo else sudo
        found = self.read(
            tmp_path, "next-kernel-module", "ec_master", sudo=sudo, modinfo=modinfo
        )
        assert found == reading

    def test_link(self, tmp_path: Path) -> None:
        """Should read the version of a link, and refuse a target without one."""
        (tmp_path / "lib.so.1.23.4").touch()
        (tmp_path / "lib.so").symlink_to("lib.so.1.23.4")
        assert self.read(tmp_path, "link", f"{tmp_path}/lib.so") == Reading("1.23.4")
        assert self.read(tmp_path, "link", f"{tmp_path}/missing/lib.so") == Reading()
        (tmp_path / "plain.so").touch()
        assert self.read(tmp_path, "link", f"{tmp_path}/plain.so") == Reading(
            error="the target of the link has no version"
        )
        # A file in the place of a folder makes the look itself fail, as root too.
        blocked = self.read(tmp_path, "link", f"{tmp_path}/plain.so/lib.so")
        assert "Not a directory" in (blocked.error or "")

    @pytest.mark.parametrize("updated", [False, True])
    def test_runner(self, tmp_path: Path, updated: bool) -> None:
        """Should read a new runner and one that made `bin` a link by an update."""
        folder = tmp_path / ("bin.2.338.2" if updated else "bin")
        folder.mkdir()
        if updated:
            (tmp_path / "bin").symlink_to(folder.name)
        dependencies = folder / "Runner.Listener.deps.json"
        dependencies.write_text('      "Runner.Listener/2.338.2": {\n')
        assert self.read(tmp_path, "runner", str(tmp_path), "macos") == Reading(
            "2.338.2"
        )
        dependencies.write_text("{}")
        assert self.read(tmp_path, "runner", str(tmp_path), "macos") == Reading(
            error="the runner names no version"
        )
        dependencies.unlink()
        assert self.read(tmp_path, "runner", str(tmp_path), "macos") == Reading()

    @pytest.mark.parametrize(
        ("xcodebuild", "reading"),
        [
            ("echo Xcode 27.2; echo Build version 27B52", Reading("27.2")),
            ("echo \"tool 'xcodebuild' requires Xcode, but\" >&2; exit 1", Reading()),
            ("echo no license >&2; exit 69", Reading(error="no license")),
        ],
    )
    def test_xcode(self, tmp_path: Path, xcodebuild: str, reading: Reading) -> None:
        """Should tell a Mac without Xcode from an Xcode that does not run."""
        found = self.read(tmp_path, "xcode", system="macos", xcodebuild=xcodebuild)
        assert found == reading


class TestScript:
    def test_windows(self) -> None:
        """Should put each item on one line, which PowerShell needs to read stdin."""
        lines = script(parse(WINDOWS)).splitlines()
        assert len(lines) == 4
        assert "'W32Time'" in lines[2]
        assert lines[3] == "'done'"


ALL_MISSING = "printf 'os\\tok\\t\\nopenssh\\tok\\t\\nchrony\\tok\\t\\n'; echo done"
"""The answer of a synnax-cx-1 that has none of its software."""


class TestMain:
    @pytest.mark.parametrize(
        ("ssh", "code", "stdout"),
        [
            (ALL_MISSING, 1, "chrony: expected any version, found nothing"),
            ("exit 255", 2, "was not checked: SSH could not connect"),
            ("exit 1", 2, "was not checked: the station did not run"),
            (
                "printf 'chrony\\terror\\tno access\\n'; echo done",
                2,
                "chrony: could not read: no access",
            ),
        ],
    )
    def test_exit_code(self, tmp_path: Path, ssh: str, code: int, stdout: str) -> None:
        """Should tell a station that differs from one that it could not read."""
        stubs = {"ssh": f"#!/bin/sh\ncat > /dev/null\n{ssh}\n"}
        run = subprocess.run(
            [sys.executable, SCRIPT, "synnax-cx-1"],
            env=stub_env(write_stubs(tmp_path, stubs)),
            capture_output=True,
            text=True,
        )
        assert run.returncode == code
        assert stdout in run.stdout

    def test_output(self, tmp_path: Path) -> None:
        """Should use the SSH configuration, and set the step output to the problems."""
        answer = (
            "printf 'os\\tok\\t24.04.5\\nopenssh\\tok\\t1\\n"
            "chrony\\terror\\tno access\\n'"
        )
        stubs = {"ssh": f'#!/bin/sh\necho "$@" > "$ARGS"\n{answer}\necho done\n'}
        output, args = tmp_path / "output", tmp_path / "args"
        run = subprocess.run(
            [
                sys.executable,
                SCRIPT,
                "synnax-cx-1",
                "--ssh-config=c",
                "--output=cx_1",
            ],
            env=stub_env(
                write_stubs(tmp_path, stubs), GITHUB_OUTPUT=str(output), ARGS=str(args)
            ),
        )
        assert run.returncode == 2
        assert " -F c synnax-cx-1 sh -s" in args.read_text()
        name, _, problems = output.read_text().partition("=")
        assert name == "cx_1"
        assert json.loads(problems) == {
            "differs": ["openssh: expected at least 1:9.6p1-3ubuntu13.20, found 1"],
            "unread": ["chrony: could not read: no access"],
        }

    @pytest.mark.parametrize("text", ["system = ", 'system = "linux"\nitems = 1'])
    def test_unusable_definition(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
        text: str,
    ) -> None:
        """Should not report a bad definition as a difference on the station."""
        (tmp_path / "a.toml").write_text(text)
        monkeypatch.setattr("check_station.STATIONS", tmp_path)
        monkeypatch.setattr("sys.argv", ["check_station.py", "a"])
        with pytest.raises(SystemExit) as exit_info:
            main()
        assert exit_info.value.code == 2
        assert "a.toml is not a usable definition" in capsys.readouterr().out

    @pytest.mark.parametrize(
        ("failure", "cause"),
        [
            (FileNotFoundError(2, "No such file or directory"), "ssh did not start"),
            (subprocess.TimeoutExpired("ssh", 180), "no answer in 180 s"),
        ],
    )
    def test_no_answer(
        self,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
        failure: Exception,
        cause: str,
    ) -> None:
        """Should not report a missing program or a hang as a difference."""

        def fail(*args: object, **kwargs: object) -> None:
            raise failure

        monkeypatch.setattr("check_station.subprocess.run", fail)
        monkeypatch.setattr("sys.argv", ["check_station.py", "synnax-cx-1"])
        with pytest.raises(SystemExit) as exit_info:
            main()
        assert exit_info.value.code == 2
        assert f"synnax-cx-1: was not checked: {cause}" in capsys.readouterr().out


class TestDefinitions:
    @pytest.mark.parametrize(
        "path", sorted(STATIONS.glob("*.toml")), ids=lambda p: p.stem
    )
    def test_definition(self, path: Path) -> None:
        """Should parse each definition, and find no network address in it."""
        text = path.read_text(encoding="utf-8")
        assert parse(text).items
        assert not re.search(r"\b\d{1,3}(\.\d{1,3}){3}\b|(\w\w:){5}\w\w|\w@\w", text)
