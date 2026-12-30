#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Compares the software of a hardware test station with its definition.

A definition is `infra/hitl-stations/<host>.toml`. It has the `system` of the station
and an `items` table. Each item has these fields:

- `read`: how to read the item, a key of READERS for the system.
- `name`: what to read, such as a package or a path from the home directory.
- `version`: the version it must have, as precise as it is written. For software that a
  person installs.
- `minimum`: the oldest version it may have. For software that updates itself.
- `value`: the exact text of a setting.

An item with none of the last three must only be present. The check then prints what it
found.

It only reads. A definition picks a reader and gives it a name, so it cannot hold a
command.

Usage: check_station.py <host> [--local]. It connects with SSH, and `--local` reads this
machine instead. Exits with 1 when the station differs, and with 2 when it could not
read the station.
"""

import argparse
import re
import shlex
import subprocess
import sys
import tomllib
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path

STATIONS = Path(__file__).resolve().parents[2] / "infra" / "hitl-stations"
_TIMEOUT = 180
_DONE = "done"

_POSIX = {
    # The version at the end of the target, such as libLabJackM.so.1.23.4.
    "link": r"readlink -f {name} | sed -nE 's/^.*[a-z]\.([0-9][0-9.]*)$/\1/p'",
}
_LINUX = _POSIX | {
    "os": '. /etc/os-release && echo "${VERSION%% *}"',
    "dpkg": "dpkg-query -W -f '${db:Status-Status} ${Version}' {name}"
    " | sed -n 's/^installed //p'",
    "opkg": "opkg list-installed {name} | sed -n 's/^[^ ]* - \\([^ ]*\\).*/\\1/p'",
    # Only below /sys, so a definition cannot print a key into the log.
    "sys": "cat /sys/{name}",
    "unit": "systemctl is-enabled {name}",
    # The version of a module for the kernel that GRUB starts next, its first entry.
    "next-kernel-module": "sudo -n grep -q '^ *set default=\"0\"$' /boot/grub/grub.cfg"
    " && modinfo -F version -k \"$(sudo -n sed -nE 's/^\\s*linux\\s+\\S*vmlinuz-(\\S+)"
    ".*/\\1/p' /boot/grub/grub.cfg | head -n 1)\" {name}",
}
_MACOS = _POSIX | {
    "os": "sw_vers -productVersion",
    "sshd": "/usr/sbin/sshd -V 2>&1 | sed -nE 's/^OpenSSH_([^ ,]+).*/\\1/p'",
    "xcode": "xcodebuild -version | sed -n 's/^Xcode //p'",
}
_FILE_VERSION = (
    "$v = (Get-Item -LiteralPath $p).VersionInfo; if ($v) {"
    " '{0}.{1}.{2}' -f $v.FileMajorPart, $v.FileMinorPart, $v.FileBuildPart }"
)
_WINDOWS = {
    "os": "$k = Get-ItemProperty 'HKLM:\\SOFTWARE\\Microsoft\\Windows NT\\"
    'CurrentVersion\'; "$($k.CurrentBuild).$($k.UBR)"',
    "library": "$p = Join-Path $env:windir\\System32 {name}; " + _FILE_VERSION,
    "program": "Get-ItemProperty 'HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\"
    "Uninstall\\*', 'HKLM:\\SOFTWARE\\WOW6432Node\\Microsoft\\Windows\\CurrentVersion\\"
    "Uninstall\\*' | Where-Object DisplayName -eq {name} |"
    " Select-Object -First 1 -ExpandProperty DisplayVersion",
    # The version of the program that a service runs.
    "service-program": "$n = {name}; $p = (Get-CimInstance Win32_Service |"
    " Where-Object Name -eq $n).PathName.Trim('\"'); " + _FILE_VERSION,
    "service": "$n = {name}; (Get-CimInstance Win32_Service |"
    " Where-Object Name -eq $n).StartMode",
    "task": "[string](Get-ScheduledTask -TaskName {name}).Settings.Enabled",
    # A processor setting of the active power plan on AC power, in percent.
    "power": "[Convert]::ToInt32(((powercfg /query SCHEME_CURRENT SUB_PROCESSOR {name}"
    " | Select-String 'AC Power Setting Index') -split ': ')[-1], 16)",
}
READERS: Mapping[str, Mapping[str, str]] = {
    "linux": _LINUX,
    "macos": _MACOS,
    "windows": _WINDOWS,
}
"""The command of each reader by system. None of them changes the station."""

_SHELLS = {
    "linux": "sh -s",
    "macos": "sh -s",
    "windows": "powershell -NoProfile -Command -",
}


class DefinitionError(ValueError):
    """A definition that the check cannot use."""


class ReadError(RuntimeError):
    """A station that did not answer in full."""


@dataclass(frozen=True)
class Item:
    key: str
    read: str
    name: str = ""
    version: str | None = None
    minimum: str | None = None
    value: str | None = None

    def difference(self, found: str) -> str | None:
        """Returns how found differs from the item, or None when it does not."""
        if not found:
            return f"expected {self._expected()}, found nothing"
        if self._accepts(found):
            return None
        return f"expected {self._expected()}, found {found}"

    def _accepts(self, found: str) -> bool:
        if self.version is not None:
            # The version 26.8.1 accepts the build 26.8.1.49158, but not 26.8.10.
            return re.match(re.escape(self.version) + r"(?!\d)", found) is not None
        if self.minimum is not None:
            return _numbers(found) >= _numbers(self.minimum)
        return self.value is None or found == self.value

    def _expected(self) -> str:
        if self.minimum is not None:
            return f"at least {self.minimum}"
        return self.version or self.value or "any version"


@dataclass(frozen=True)
class Station:
    system: str
    items: tuple[Item, ...]


def _numbers(version: str) -> list[int]:
    return [int(n) for n in re.findall(r"\d+", version)]


def parse(text: str) -> Station:
    """Returns the station that a definition describes.

    :raises DefinitionError: If a field is unknown, or an item names no known reader.
    """
    data = tomllib.loads(text)
    if data.keys() != {"system", "items"} or data["system"] not in READERS:
        raise DefinitionError(f"needs `items` and a `system` of {', '.join(READERS)}")
    readers = READERS[data["system"]]
    items = []
    for key, fields in data["items"].items():
        try:
            item = Item(key=key, **fields)
        except TypeError as e:
            raise DefinitionError(f"{key}: {e}") from e
        if not re.fullmatch(r"[a-z0-9-]+", key):
            raise DefinitionError(f"{key}: use lowercase letters, digits, and hyphens")
        if not all(isinstance(field, str) for field in fields.values()):
            raise DefinitionError(f"{key}: each field must be text")
        if item.read not in readers:
            raise DefinitionError(f"{key}: `read` must be one of {', '.join(readers)}")
        if ("{name}" in readers[item.read]) != bool(item.name):
            raise DefinitionError(f"{key}: `name` does not fit the reader {item.read}")
        # A leading hyphen would reach the command as an option.
        if not re.fullmatch(r"([\w/][\w ./+()-]*)?", item.name) or ".." in item.name:
            raise DefinitionError(f"{key}: `name` has a character that is not allowed")
        if sum(f is not None for f in (item.version, item.minimum, item.value)) > 1:
            raise DefinitionError(f"{key}: set one of `version`, `minimum`, `value`")
        items.append(item)
    return Station(system=data["system"], items=tuple(items))


def script(station: Station) -> str:
    """Returns the script that prints `<key><tab><value>` for each item."""

    def command(item: Item) -> str:
        name = f"'{item.name}'" if windows else shlex.quote(item.name)
        return READERS[station.system][item.read].replace("{name}", name)

    windows = station.system == "windows"
    if windows:
        # PowerShell reads its script line by line from stdin, so each item is one line.
        lines = ["$ProgressPreference = $ErrorActionPreference = 'SilentlyContinue'"]
        lines += [
            f'$r = $null; $r = & {{ {command(i)} }}; "{i.key}`t$(@($r)[0])"'
            for i in station.items
        ]
        return "\n".join([*lines, f"'{_DONE}'", ""])
    lines = ["cd"]
    lines += [
        f"r=$({{ {command(i)}; }} 2>/dev/null"
        f" </dev/null | head -n 1); printf '%s\\t%s\\n' {i.key} \"$r\""
        for i in station.items
    ]
    return "\n".join([*lines, f"echo {_DONE}", ""])


def values(output: str) -> dict[str, str]:
    """Returns the value of each item in the output of a script.

    :raises ReadError: If the output stops before its end.
    """
    lines = [line.strip("\r\n") for line in output.splitlines()]
    if _DONE not in lines:
        raise ReadError("the station did not run the whole script")
    pairs = (line.partition("\t") for line in lines)
    return {key: value.strip() for key, tab, value in pairs if tab}


def report(station: Station, found: Mapping[str, str]) -> tuple[bool, list[str]]:
    """Returns whether the station matches, and one line for each item."""
    ok = True
    lines = []
    for item in station.items:
        difference = item.difference(found.get(item.key, ""))
        ok = ok and difference is None
        lines.append(f"{item.key}: {difference or f'ok, {found[item.key]}'}")
    return ok, lines


def _read(station: Station, host: str | None) -> str:
    shell = _SHELLS[station.system]
    command = shlex.split(shell)
    if host is not None:
        ssh = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"]
        command = [*ssh, host, shell]
    try:
        run = subprocess.run(
            command,
            input=script(station).encode(),
            capture_output=True,
            timeout=_TIMEOUT,
        )
    except subprocess.TimeoutExpired as e:
        raise ReadError(f"no answer in {_TIMEOUT} s") from e
    if run.returncode == 255:
        raise ReadError("SSH could not connect")
    return run.stdout.decode(errors="replace")


def main() -> None:
    hosts = sorted(path.stem for path in STATIONS.glob("*.toml"))
    parser = argparse.ArgumentParser(description="Checks a hardware test station.")
    parser.add_argument("host", choices=hosts)
    parser.add_argument("--local", action="store_true", help="read this machine")
    args = parser.parse_args()
    station = parse((STATIONS / f"{args.host}.toml").read_text(encoding="utf-8"))
    try:
        found = values(_read(station, None if args.local else args.host))
    except ReadError as e:
        print(f"{args.host} was not checked: {e}", file=sys.stderr)
        sys.exit(2)
    ok, lines = report(station, found)
    print("\n".join(f"{args.host}: {line}" for line in lines))
    if not ok:
        sys.exit(1)


if __name__ == "__main__":
    main()
