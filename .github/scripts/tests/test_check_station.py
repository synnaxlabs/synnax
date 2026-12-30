#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The outputs in this file were recorded on the stations."""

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
    parse,
    report,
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
openssh\t1:9.6p1-3ubuntu13.20
chrony\t4.5-1ubuntu4.2
ni-daqmx\t26.8.1.49158-0+f6
igh-ethercat\t1.7.0 unknown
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
WINDOWS_OUTPUT = "os\t26200.10248\r\nwindows-time-service\tDisabled\r\ndone\r\n"


def item(text: str) -> str:
    """Returns a Linux definition with one item that has the given fields."""
    return f'system = "linux"\n[items.a]\n{text}'


class TestReport:
    @pytest.mark.parametrize(
        ("definition", "output"), [(LINUX, LINUX_OUTPUT), (WINDOWS, WINDOWS_OUTPUT)]
    )
    def test_matches(self, definition: str, output: str) -> None:
        """Should pass a station that has what its definition states."""
        ok, lines = report(parse(definition), values(output))
        assert ok
        assert all(": ok, " in line for line in lines)

    def test_missing_module(self) -> None:
        """Should report a next kernel that has no EtherCAT module, and only that."""
        output = LINUX_OUTPUT.replace("1.7.0 unknown", "")
        ok, lines = report(parse(LINUX), values(output))
        assert not ok
        assert [line for line in lines if ": ok, " not in line] == [
            "igh-ethercat: expected 1.7.0, found nothing"
        ]

    def test_every_difference(self) -> None:
        """Should report each item that differs, not only the first."""
        output = LINUX_OUTPUT.replace("26.8.1.", "25.8.1.").replace("13.20", "13.9")
        ok, lines = report(parse(LINUX), values(output))
        assert not ok
        assert lines[0] == (
            "openssh: expected at least 1:9.6p1-3ubuntu13.20, found 1:9.6p1-3ubuntu13.9"
        )
        assert lines[2] == "ni-daqmx: expected 26.8.1, found 25.8.1.49158-0+f6"

    def test_item_without_output(self) -> None:
        """Should report an item that the station printed nothing for."""
        ok, lines = report(parse(LINUX), {})
        assert not ok
        assert lines[1] == "chrony: expected any version, found nothing"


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


class TestScript:
    @pytest.mark.skipif(sys.platform == "win32", reason="needs sh")
    def test_reads_links(self, tmp_path: Path) -> None:
        """Should print the value of each item, and nothing for one that is missing."""
        (tmp_path / "libLabJackM.so.1.23.4").touch()
        (tmp_path / "libLabJackM.so").symlink_to("libLabJackM.so.1.23.4")
        station = parse(
            f"""
            system = "linux"
            items.ljm = {{ read = "link", name = "{tmp_path}/libLabJackM.so" }}
            items.missing = {{ read = "link", name = "{tmp_path}/missing" }}
            """
        )
        run = subprocess.run(
            ["sh", "-s"], input=script(station), capture_output=True, text=True
        )
        assert values(run.stdout) == {"ljm": "1.23.4", "missing": ""}

    def test_windows(self) -> None:
        """Should put each item on one line, which PowerShell needs to read stdin."""
        lines = script(parse(WINDOWS)).splitlines()
        assert len(lines) == 4
        assert "'W32Time'" in lines[2]
        assert lines[3] == "'done'"


class TestMain:
    @pytest.mark.parametrize(
        ("ssh", "code", "stdout", "stderr"),
        [
            ("echo done", 1, "chrony: expected any version, found nothing", ""),
            ("exit 255", 2, "", "was not checked: SSH could not connect"),
            ("exit 1", 2, "", "was not checked: the station did not run"),
        ],
    )
    def test_exit_code(
        self, tmp_path: Path, ssh: str, code: int, stdout: str, stderr: str
    ) -> None:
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
        assert stderr in run.stderr


class TestDefinitions:
    @pytest.mark.parametrize(
        "path", sorted(STATIONS.glob("*.toml")), ids=lambda p: p.stem
    )
    def test_definition(self, path: Path) -> None:
        """Should parse each definition, and find no network address in it."""
        text = path.read_text(encoding="utf-8")
        assert parse(text).items
        assert not re.search(r"\b\d{1,3}(\.\d{1,3}){3}\b|(\w\w:){5}\w\w|\w@\w", text)
