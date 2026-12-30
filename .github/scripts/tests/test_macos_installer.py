#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
import xml.etree.ElementTree as ET
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

import pytest
from scripts_common import stub_env, write_stub, write_stubs

from check_macos_floor import FLOOR

SOURCE = Path(__file__).resolve().parents[1] / "macos_installer"
DISTRIBUTION = ET.parse(SOURCE / "distribution.xml").getroot()

LINK = "/usr/local/bin/synnax"
SERVICE = "/Library/LaunchDaemons/com.synnaxlabs.core.plist"
INSTALLED = '"/Library/Application Support/synnax-core/synnax"'

# Stands in for the objects that Installer gives a script.
CHECK = """
const mac = JSON.parse(process.argv[1]);
const my = { result: {} };
const compare = (a, b) => {
    const [x, y] = [a, b].map((v) => v.split(".").map(Number));
    const i = x.findIndex((n, i) => n !== y[i]);
    return i < 0 ? 0 : Math.sign(x[i] - y[i]);
};
const system = {
    sysctl: (name) => mac.sysctl[name],
    compareVersions: compare,
    files: {
        fileExistsAtPath: (path) => mac.files.includes(path),
        bundleAtPath: () =>
            mac.tool == null ? undefined : { CFBundleShortVersionString: mac.tool },
    },
};
"""

APPLE = {"hw.machine": "arm64", "hw.optional.arm64": 1}
ROSETTA = {"hw.machine": "x86_64", "hw.optional.arm64": 1}
INTEL = {"hw.machine": "x86_64"}


def check(
    version: str = "0.64.0",
    sysctl: dict[str, Any] = APPLE,
    files: tuple[str, ...] = (),
    tool: str | None = None,
) -> tuple[bool, dict[str, str]]:
    """Returns the answer of the check before the install, and what it shows."""
    script = DISTRIBUTION.findtext("script") or ""
    mac = {"sysctl": sysctl, "files": files, "tool": tool}
    end = "console.log(JSON.stringify([check(), my.result]));"
    output = subprocess.check_output(
        [
            "node",
            "--eval",
            CHECK + script.replace("@VERSION@", version) + end,
            json.dumps(mac),
        ],
        text=True,
    )
    passed, result = json.loads(output)
    return passed, result


class TestCheck:
    """Tests for what Installer checks before the package changes anything."""

    @pytest.mark.parametrize("sysctl", [APPLE, ROSETTA, {}])
    def test_should_pass_on_apple_silicon(self, sysctl: dict[str, Any]) -> None:
        assert check(sysctl=sysctl) == (True, {})

    def test_should_refuse_an_intel_processor(self) -> None:
        passed, result = check(sysctl=INTEL)
        assert not passed
        assert result["type"] == "Fatal"
        assert "Intel processor" in result["title"]

    @pytest.mark.parametrize(
        ("version", "tool"),
        [
            ("0.64.0", "0.63.2"),
            ("0.64.0", "0.64.0"),
            ("0.64.0", "0.64.0-rc.3"),
            # Only the service knows which of two candidates is newer.
            ("0.64.0-rc.1", "0.64.0-rc.2"),
        ],
    )
    def test_should_pass_over_the_same_or_an_older_core(
        self, version: str, tool: str
    ) -> None:
        assert check(version, files=(LINK, SERVICE), tool=tool) == (True, {})

    def test_should_refuse_over_a_newer_core(self) -> None:
        passed, result = check("0.64.0", files=(LINK, SERVICE), tool="0.65.1")
        assert not passed
        assert result["type"] == "Fatal"
        assert "Core 0.65.1 is installed" in result["message"]
        assert "this package has Core 0.64.0" in result["message"]

    def test_should_warn_about_a_core_that_someone_starts_in_a_terminal(self) -> None:
        passed, result = check(files=(LINK,))
        assert not passed
        assert result["type"] == "Warn"
        assert LINK in result["title"]
        assert "/usr/local/synnax/config.yaml" in result["message"]
        assert "port 9090" in result["message"]

    def test_should_refuse_a_macos_that_the_core_does_not_support(self) -> None:
        version = DISTRIBUTION.find("volume-check/allowed-os-versions/os-version")
        assert version is not None
        assert version.get("min") == ".".join(map(str, FLOOR))


# Logs its arguments and environment, then does what the file of the command says.
SYNNAX = """#!/bin/bash
cd "$(dirname "$0")"
echo "synnax $*" >> log
env | sort > "env"
file="$1-$2"
[ ! -e "$file" ] || { cat "$file" >&2; exit 1; }
echo "did $1 $2"
"""

STUBS = {
    # Only the user of the screen is asked for.
    "stat": """#!/bin/bash
cat "$STATE/person"
""",
    "launchctl": """#!/bin/bash
echo "asuser $2" >> "$LOG"
shift 2
exec "$@"
""",
    "sudo": """#!/bin/bash
[ "$1 $2" = "-H -u" ] || exit 9
echo "sudo $3" >> "$LOG"
shift 3
exec "$@"
""",
    "osascript": """#!/bin/bash
printf 'alert %s: %s\\n' "${@: -2:1}" "${@: -1}" >> "$LOG"
""",
    "open": """#!/bin/bash
echo "open $1" >> "$LOG"
[ ! -e "$STATE/gone" ] || { rm "$STATE/gone"; exit 1; }
""",
    "sleep": """#!/bin/bash
""",
}


@dataclass
class Mac:
    """A stand-in for a Mac on which the script of the package executes."""

    path: Path
    installed: bool = False
    # An update that lost power can leave the service with no binary.
    binary: bool = True
    # The config file of a Core that a person starts in a terminal.
    old_config: bool = False
    person: int = 501
    fails: dict[str, str] = field(default_factory=dict)
    env: dict[str, str] = field(default_factory=dict)

    @property
    def tool(self) -> str:
        return "/Applications/Synnax Core Manager.app"

    def install(self) -> tuple[int, list[str], str]:
        """Returns the exit code, each command, and the output of the script."""
        scripts = self.path / "scripts with a space"
        scripts.mkdir()
        service = self.path / "service.plist"
        binary = self.path / "installed synnax"
        if self.installed:
            service.touch()
            if self.binary:
                binary.touch()
        config = self.path / "config.yaml"
        if self.old_config:
            config.touch()
        script = (SOURCE / "postinstall").read_text()
        for path, stand_in in (
            (SERVICE, service),
            (INSTALLED, binary),
            ("/usr/local/synnax/config.yaml", config),
        ):
            assert path in script
            script = script.replace(path, f'"{stand_in}"')
        write_stub(scripts / "postinstall", script)
        write_stub(scripts / "synnax", SYNNAX)
        for command, error in self.fails.items():
            (scripts / command).write_text(error)
        (self.path / "person").write_text(str(self.person))
        log = scripts / "log"
        result = subprocess.run(
            [str(scripts / "postinstall")],
            env=stub_env(
                write_stubs(self.path / "bin", STUBS),
                LOG=str(log),
                STATE=str(self.path),
                SYNNAX_LISTEN="0.0.0.0:1",
                **self.env,
            ),
            capture_output=True,
            text=True,
        )
        assert "SYNNAX_LISTEN" not in (scripts / "env").read_text()
        output = result.stdout + result.stderr
        return result.returncode, log.read_text().splitlines(), output


INSTALL = "synnax service install --config  --encrypt"
START = "synnax service start"
UPDATE = "synnax update from-package"
PORT = "Error: the Core did not start: port 9090 is in use by synnax"


@pytest.fixture
def mac(tmp_path: Path) -> Mac:
    return Mac(tmp_path)


class TestPostinstall:
    """Tests for the script that macOS starts as root."""

    def test_should_install_the_service_and_open_the_tool_for_the_person(
        self, mac: Mac
    ) -> None:
        code, commands, output = mac.install()
        assert code == 0
        assert commands == [
            INSTALL,
            START,
            "asuser 501",
            "sudo #501",
            f"open {mac.tool}",
        ]
        assert "did service install" in output

    def test_should_take_the_config_and_the_data_of_an_old_core(self, mac: Mac) -> None:
        mac.old_config = True
        code, commands, _ = mac.install()
        assert code == 0
        config = mac.path / "config.yaml"
        assert commands[:2] == [
            f"synnax service install --config {config} --copy-data",
            START,
        ]

    def test_should_update_an_installed_service(self, mac: Mac) -> None:
        mac.installed = True
        code, commands, _ = mac.install()
        assert code == 0
        assert commands == [UPDATE, "asuser 501", "sudo #501", f"open {mac.tool}"]

    def test_should_install_the_core_again_when_an_update_lost_it(
        self, mac: Mac
    ) -> None:
        mac.installed, mac.binary = True, False
        code, commands, _ = mac.install()
        assert code == 0
        assert commands[:2] == [INSTALL, START]
        assert UPDATE not in commands

    @pytest.mark.parametrize(
        ("person", "env"), [(0, {}), (501, {"COMMAND_LINE_INSTALL": "1"})]
    )
    def test_should_open_nothing_without_a_person(
        self, mac: Mac, person: int, env: dict[str, str]
    ) -> None:
        mac.person, mac.env = person, env
        code, commands, _ = mac.install()
        assert code == 0
        assert commands == [INSTALL, START]

    def test_should_open_the_tool_again_while_an_update_replaces_it(
        self, mac: Mac
    ) -> None:
        mac.installed = True
        (mac.path / "gone").touch()
        code, commands, _ = mac.install()
        assert code == 0
        assert commands.count(f"open {mac.tool}") == 2

    @pytest.mark.parametrize(
        ("installed", "command", "title"),
        [
            (False, "service-install", "Failed to install Synnax Core"),
            (True, "update-from-package", "Failed to update Synnax Core"),
        ],
    )
    def test_should_tell_the_person_why_it_fails(
        self, mac: Mac, installed: bool, command: str, title: str
    ) -> None:
        reason = 'Core 0.63.0 is "older" than $(id)'
        mac.installed, mac.fails = installed, {command: f"Step 1.\nError: {reason}\n"}
        code, commands, output = mac.install()
        assert code == 1
        assert commands[-1] == f"alert {title}: {reason}"
        assert START not in commands
        assert reason in output

    def test_should_only_log_a_failure_without_a_person(self, mac: Mac) -> None:
        mac.person, mac.fails = 0, {"service-install": "Error: the disk is full"}
        code, commands, output = mac.install()
        assert (code, commands) == (1, [INSTALL])
        assert "the disk is full" in output

    def test_should_leave_a_core_that_does_not_start_to_the_tool(
        self, mac: Mac
    ) -> None:
        mac.fails = {"service-start": PORT}
        code, commands, _ = mac.install()
        assert code == 0
        assert commands[-1] == f"open {mac.tool}"

    def test_should_fail_when_the_core_does_not_start_without_a_person(
        self, mac: Mac
    ) -> None:
        mac.person, mac.fails = 0, {"service-start": PORT}
        code, commands, output = mac.install()
        assert (code, commands) == (1, [INSTALL, START])
        assert PORT in output
