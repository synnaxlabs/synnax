#  Copyright 2027 Synnax Labs, Inc.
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
- `minimum`: the oldest version it may have, for software that updates itself, or the
  smallest amount.
- `value`: the exact text of a setting.

An item with none of the last three must only be present. The check then prints what it
found.

Software that is not there is a difference. When a reader fails, such as for a missing
permission, the check prints the cause and does not call the software missing.

It only reads. A definition picks a reader and gives it a name, so it cannot hold a
command.

Usage: check_station.py <host> [--local] [--ssh-config <file>] [--output <name>]. It
connects with SSH, and `--local` reads this machine instead. `--output` also sets that
GitHub step output to the problems, which report_stations.py reads. Exits with 1 when
the station differs, and with 2 when it could not read the definition, the station, or
one of its items.
"""

import argparse
import json
import os
import re
import shlex
import subprocess
import sys
import tempfile
import tomllib
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path

STATIONS = Path(__file__).resolve().parents[2] / "infra" / "hitl-stations"
_TIMEOUT = 180
_DONE = "done"

# A reader prints what it found and succeeds, or prints nothing when the software is not
# there. When it cannot tell, it fails and prints the cause to stderr.
_POSIX = r"""
export LC_ALL=C
fail() { printf '%s\n' "$1" >&2; exit 1; }
# Ends the reader when a path does not exist, and fails when it cannot look.
need() {
    e=$(ls -dL -- "$1" 2>&1 >/dev/null) && return
    case $e in *"No such file"*) exit 0 ;; esac
    fail "$e"
}
known() { [ -n "$1" ] || fail "$2"; printf '%s\n' "$1"; }
show() {
    if v=$(reader 2>/dev/null </dev/null); then s=ok; else
        s=error
        v=$(reader 2>&1 >/dev/null </dev/null)
    fi
    printf '%s\t%s\t%s\n' "$1" "$s" "$(printf '%s\n' "$v" | head -n 1)"
}
cd
"""
# The free space of the disk that holds a path.
_FREE_SPACE = (
    "v=$(df -Pk {name}) || exit;"
    " printf '%s\\n' \"$v\" | awk 'NR == 2 { printf \"%d GB\\n\", $4 / 1048576 }'"
)
_LINUX = {
    "os": '. /etc/os-release && known "${VERSION%% *}" "os-release has no version"',
    # It exits with 1 when no package has the name, and with 2 for an error.
    "dpkg": "v=$(dpkg-query -W -f '${db:Status-Status} ${Version}' {name})"
    " || [ $? -eq 1 ] || exit 2; printf '%s\\n' \"$v\" | sed -n 's/^installed //p'",
    "opkg": "v=$(opkg list-installed {name}) || exit;"
    " printf '%s\\n' \"$v\" | sed -n 's/^[^ ]* - \\([^ ]*\\).*/\\1/p'",
    # The version at the end of the target, such as libLabJackM.so.1.23.4.
    "link": "need {name}; v=$(readlink -f {name}) || exit;"
    " known \"$(printf '%s\\n' \"$v\" | sed -nE 's/^.*[a-z]\\.([0-9][0-9.]*)$/\\1/p')\""
    ' "the target of the link has no version"',
    # Only below /sys, so a definition cannot print a key into the log.
    "sys": "need /sys/{name}; cat /sys/{name}",
    "free-space": _FREE_SPACE,
    "unit": "systemctl show -P UnitFileState {name}",
    # The version of a module for the kernel that GRUB starts next, its first entry.
    "next-kernel-module": "g=$(sudo -n cat /boot/grub/grub.cfg) || exit;"
    " printf '%s\\n' \"$g\" | grep -q '^ *set default=\"0\"$'"
    ' || fail "GRUB does not start its first entry by default";'
    " k=$(printf '%s\\n' \"$g\""
    " | sed -nE 's/^[[:blank:]]*linux[[:blank:]].*vmlinuz-([^[:blank:]]+).*/\\1/p'"
    " | head -n 1);"
    ' [ -n "$k" ] || fail "grub.cfg names no kernel";'
    ' if v=$(modinfo -F version -k "$k" {name} 2>&1); then printf \'%s\\n\' "$v"; else'
    ' case $v in *"Module "*" not found"*) ;; *) fail "$v" ;; esac; fi',
}
_MACOS = {
    "os": "sw_vers -productVersion",
    "free-space": _FREE_SPACE,
    "sshd": 'v=$(/usr/sbin/sshd -V 2>&1) || fail "$v";'
    " known \"$(printf '%s\\n' \"$v\" | sed -nE 's/^OpenSSH_([^ ,]+).*/\\1/p')\""
    ' "sshd printed no version"',
    # Without Xcode, the command line tools answer that xcodebuild requires it.
    "xcode": "if v=$(xcodebuild -version 2>&1); then"
    " known \"$(printf '%s\\n' \"$v\" | sed -n 's/^Xcode //p')\""
    ' "xcodebuild printed no version"; else'
    ' case $v in *"requires Xcode"*) ;; *) fail "$v" ;; esac; fi',
    # The folder of a GitHub runner. `Runner.Listener --version` would write a log file.
    "runner": 'f={name}/bin/Runner.Listener.deps.json; need "$f"; v=$(sed -nE'
    ' \'s|^ *"Runner\\.Listener/([0-9.]+)": .*|\\1|p\' "$f") || exit;'
    ' known "$v" "the runner names no version"',
}
_FILE_VERSION = (
    "try { $v = (Get-Item -LiteralPath $p).VersionInfo }"
    " catch [System.Management.Automation.ItemNotFoundException] { return };"
    ' if (-not $v.FileVersion) { throw "$p has no version" };'
    " '{0}.{1}.{2}' -f $v.FileMajorPart, $v.FileMinorPart, $v.FileBuildPart"
)
# Windows leaves out a service that the user may not read, but its key stays readable.
_SERVICE = (
    "$n = {name}; $s = Get-CimInstance Win32_Service | Where-Object Name -eq $n;"
    " if (-not $s) {"
    ' if (Test-Path "HKLM:\\SYSTEM\\CurrentControlSet\\Services\\$n")'
    " { throw 'this user may not read the service' }; return }; "
)
_WINDOWS = {
    "os": "$k = Get-ItemProperty 'HKLM:\\SOFTWARE\\Microsoft\\Windows NT\\"
    "CurrentVersion'; if (-not $k.UBR) { throw 'the registry has no build' };"
    ' "$($k.CurrentBuild).$($k.UBR)"',
    "library": "$p = Join-Path $env:windir\\System32 {name}; " + _FILE_VERSION,
    # An entry that cannot be read matters only when no other entry has the name.
    "program": "$e = $null; $r = Get-ItemProperty"
    " 'HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*',"
    " 'HKLM:\\SOFTWARE\\WOW6432Node\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*'"
    " -ErrorAction SilentlyContinue -ErrorVariable e |"
    " Where-Object DisplayName -eq {name} | Select-Object -First 1;"
    " if ($r -and -not $r.DisplayVersion) { throw 'the program has no version' };"
    " if ($r) { $r.DisplayVersion } elseif ($e) { throw $e[0] }",
    # The version of the program that a service runs.
    "service-program": _SERVICE + "$p = $s.PathName;"
    " if (-not $p) { throw 'this user may not read the service' };"
    " $p = $p.Trim('\"'); " + _FILE_VERSION,
    "service": _SERVICE + "if (-not $s.StartMode)"
    " { throw 'this user may not read the service' }; $s.StartMode",
    # GetTask refuses a task that the user may not read. Get-ScheduledTask leaves it
    # out.
    "task": "$t = New-Object -ComObject Schedule.Service; $t.Connect();"
    " try { [string]$t.GetFolder('\\').GetTask({name}).Enabled }"
    " catch [System.IO.FileNotFoundException] { return }",
    "free-space": "'{0} GB' -f [math]::Floor((Get-PSDrive {name}).Free / 1GB)",
    # A processor setting of the active power plan on AC power, in percent.
    "power": "$o = powercfg /query SCHEME_CURRENT SUB_PROCESSOR {name};"
    ' if ($LASTEXITCODE) { throw "powercfg failed with $LASTEXITCODE" };'
    " $m = $o | Select-String 'AC Power Setting Index';"
    " if (-not $m) { throw 'powercfg printed no AC setting' };"
    " [Convert]::ToInt32(($m -split ': ')[-1], 16)",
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
class Reading:
    """What a reader found. The error is the cause when it could not tell."""

    found: str = ""
    error: str | None = None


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

    :raises DefinitionError: If the text is not TOML, a field is unknown, or an item
        names no known reader.
    """
    try:
        data = tomllib.loads(text)
    except tomllib.TOMLDecodeError as e:
        raise DefinitionError(str(e)) from e
    if data.keys() != {"system", "items"} or str(data["system"]) not in READERS:
        raise DefinitionError(f"needs `items` and a `system` of {', '.join(READERS)}")
    readers = READERS[data["system"]]
    if not isinstance(data["items"], dict):
        raise DefinitionError("`items` must be a table")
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
    """Returns the script that prints `<key><tab><status><tab><text>` for each item."""

    def command(item: Item) -> str:
        name = f"'{item.name}'" if windows else shlex.quote(item.name)
        return READERS[station.system][item.read].replace("{name}", name)

    windows = station.system == "windows"
    if windows:
        # PowerShell reads its script line by line from stdin, so each item is one line.
        lines = [
            "$ProgressPreference = 'SilentlyContinue'; $ErrorActionPreference = 'Stop'"
        ]
        lines += [
            f'try {{ $r = & {{ {command(i)} }}; "{i.key}`tok`t$(@($r)[0])" }} catch'
            f" {{ \"{i.key}`terror`t$($_.Exception.Message -replace '\\s+', ' ')\" }}"
            for i in station.items
        ]
        return "\n".join([*lines, f"'{_DONE}'", ""])
    lines = [f"reader() {{ {command(i)}; }}; show {i.key}" for i in station.items]
    return "\n".join([_POSIX, *lines, f"echo {_DONE}", ""])


def values(output: str) -> dict[str, Reading]:
    """Returns the reading of each item in the output of a script.

    :raises ReadError: If the output stops before its end.
    """
    lines = [line.strip("\r\n") for line in output.splitlines()]
    if _DONE not in lines:
        raise ReadError("the station did not run the whole script")
    readings = {}
    for line in lines:
        key, _, rest = line.partition("\t")
        status, tab, text = rest.partition("\t")
        text = text.strip()
        if tab and status == "ok":
            readings[key] = Reading(found=text)
        elif tab:
            readings[key] = Reading(error=text or "the reader gave no cause")
    return readings


def compare(station: Station, readings: Mapping[str, Reading]) -> list[tuple[int, str]]:
    """Returns the exit code and the text of each item."""
    results = []
    for item in station.items:
        reading = readings.get(item.key, Reading(error="the station gave no answer"))
        if reading.error is not None:
            results.append((2, f"{item.key}: could not read: {reading.error}"))
        elif difference := item.difference(reading.found):
            results.append((1, f"{item.key}: {difference}"))
        else:
            results.append((0, f"{item.key}: ok, {reading.found}"))
    return results


def _read(station: Station, host: str | None, config: str | None) -> str:
    shell = _SHELLS[station.system]
    command = shlex.split(shell)
    if host is not None:
        ssh = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"]
        if config is not None:
            ssh += ["-F", config]
        command = [*ssh, host, shell]
    # Windows OpenSSH does not exit while its output is a pipe, so it writes to a file.
    with tempfile.TemporaryFile() as source, tempfile.TemporaryFile() as output:
        source.write(script(station).encode())
        source.seek(0)
        try:
            run = subprocess.run(
                command,
                stdin=source,
                stdout=output,
                stderr=subprocess.DEVNULL,
                timeout=_TIMEOUT,
            )
        except subprocess.TimeoutExpired as e:
            raise ReadError(f"no answer in {_TIMEOUT} s") from e
        except OSError as e:
            raise ReadError(f"{command[0]} did not start: {e.strerror}") from e
        if run.returncode == 255:
            raise ReadError("SSH could not connect")
        output.seek(0)
        return output.read().decode(errors="replace")


def _check(host: str, local: bool, config: str | None) -> list[tuple[int, str]]:
    path = STATIONS / f"{host}.toml"
    try:
        station = parse(path.read_text(encoding="utf-8"))
        readings = values(_read(station, None if local else host, config))
    except (DefinitionError, OSError, UnicodeDecodeError) as e:
        return [(2, f"{path.name} is not a usable definition: {e}")]
    except ReadError as e:
        return [(2, f"was not checked: {e}")]
    return compare(station, readings)


def main() -> None:
    hosts = sorted(path.stem for path in STATIONS.glob("*.toml"))
    parser = argparse.ArgumentParser(description="Checks a hardware test station.")
    parser.add_argument("host", choices=hosts)
    parser.add_argument("--local", action="store_true", help="read this machine")
    parser.add_argument("--ssh-config", help="the SSH configuration file to use")
    parser.add_argument("--output", help="the GitHub step output to set")
    args = parser.parse_args()
    results = _check(args.host, args.local, args.ssh_config)
    print("\n".join(f"{args.host}: {text}" for _, text in results))
    if args.output is not None:
        problems = {
            "differs": [text for code, text in results if code == 1],
            "unread": [text for code, text in results if code == 2],
        }
        with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as file:
            file.write(f"{args.output}={json.dumps(problems)}\n")
    sys.exit(max(code for code, _ in results))


if __name__ == "__main__":
    main()
