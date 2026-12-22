#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when a runtime floor of a published Python package is above the SPEC 0 window.

Usage: check_spec0_py.py [pyproject.toml ...]

For each supported Python (from the classifiers) and each platform CI tests, a floor
must not be a newer minor than the oldest release of the last 24 months that has a
wheel for that environment. A pure Python release counts only when each dependency it
pins with == has a wheel too. The floor's own release must have a wheel there. A
dependency in EXCEPTIONS can have a floor up to the version it names.

It reads PyPI. When PyPI cannot be read, it prints a warning and passes, so an outage
does not fail a pull request.
"""

import http.client
import json
import re
import sys
import time
import tomllib
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, date, datetime
from pathlib import Path
from typing import Any

from packaging.requirements import Requirement
from packaging.utils import canonicalize_name
from packaging.version import InvalidVersion, Version

PYPROJECTS = ("alamos/py", "client/py", "freighter/py", "x/py")
WINDOW_YEARS = 2
# The highest floor a dependency can have when the code needs a newer release than the
# window allows, or an older release has a known vulnerability.
EXCEPTIONS: dict[str, Version] = {
    # synnax-x uses Field exclude_if.
    "pydantic": Version("2.12.0"),
    # Older releases have CVE-2026-141412 to CVE-2026-141415.
    "urllib3": Version("2.8.1"),
    # Freighter uses the sync reconnect and decoded proxy credentials.
    "websockets": Version("17.2"),
}
_CLASSIFIER = re.compile(r"^Programming Language :: Python :: (3\.\d+)$")


@dataclass(frozen=True)
class Platform:
    name: str
    sys_platform: str
    machine: str
    tags: tuple[str, ...]

    def matches(self, tag: str) -> bool:
        if self.sys_platform == "win32":
            return tag in self.tags
        prefix = "manylinux" if self.sys_platform == "linux" else "macosx"
        return tag.startswith(prefix) and tag.endswith(self.tags)


PLATFORMS = (
    Platform("Linux x86_64", "linux", "x86_64", ("_x86_64",)),
    Platform("Linux ARM", "linux", "aarch64", ("_aarch64",)),
    Platform("macOS ARM", "darwin", "arm64", ("_arm64", "_universal2")),
    Platform("macOS x86_64", "darwin", "x86_64", ("_x86_64", "_universal2")),
    Platform("Windows x64", "win32", "AMD64", ("win_amd64",)),
    Platform("Windows ARM", "win32", "ARM64", ("win_arm64",)),
)


@dataclass(frozen=True)
class Environment:
    python: str
    platform: Platform

    def markers(self) -> dict[str, str]:
        system = {"linux": "Linux", "darwin": "Darwin", "win32": "Windows"}
        return {
            "python_version": self.python,
            "python_full_version": f"{self.python}.0",
            "sys_platform": self.platform.sys_platform,
            "platform_machine": self.platform.machine,
            "platform_system": system[self.platform.sys_platform],
            "os_name": "nt" if self.platform.sys_platform == "win32" else "posix",
            "implementation_name": "cpython",
            "platform_python_implementation": "CPython",
            "extra": "",
        }

    def supports(self, filename: str) -> bool:
        """Returns whether the wheel with the given filename installs here."""
        if not filename.endswith(".whl"):
            return False
        python_tags, abi, platforms = filename[:-4].split("-")[-3:]
        target = int(self.python.split(".")[1])
        python_ok = False
        for tag in python_tags.split("."):
            if tag in ("py3", "py2"):
                python_ok = abi == "none"
            elif m := re.fullmatch(r"cp3(\d+)", tag):
                minor = int(m.group(1))
                python_ok = (abi in (tag, "none") and minor == target) or (
                    abi == "abi3" and minor <= target
                )
            if python_ok:
                break
        if not python_ok:
            return False
        return any(p == "any" or self.platform.matches(p) for p in platforms.split("."))


class FetchError(Exception):
    """PyPI could not be read."""


class PyPI:
    """Reads the PyPI JSON API once for each path."""

    def __init__(self, fetch: Callable[[str], Any]):
        self._fetch = fetch
        self._cache: dict[str, Any] = {}
        self._projects: dict[str, Project] = {}

    def get(self, path: str) -> Any:
        if path not in self._cache:
            self._cache[path] = self._fetch(path)
        return self._cache[path]

    def project(self, name: str) -> "Project":
        name = canonicalize_name(name)
        if name not in self._projects:
            self._projects[name] = Project(self, name)
        return self._projects[name]


def fetch_pypi(
    path: str,
    urlopen: Callable[..., Any] = urllib.request.urlopen,
    sleep: Callable[[float], None] = time.sleep,
) -> Any:
    """Returns the PyPI JSON for a project or a release, such as numpy/2.3.0."""
    url = f"https://pypi.org/pypi/{path}/json"
    failures = 0
    while True:
        try:
            with urlopen(url, timeout=30) as response:
                return json.load(response)
        # OSError covers URLError, timeouts, resets, and TLS errors while reading.
        except (OSError, http.client.HTTPException, json.JSONDecodeError) as err:
            failures += 1
            if failures == 3:
                raise FetchError(f"cannot read {url}: {err}") from err
            sleep(2 ** (failures - 1))


def _cutoff(today: date) -> date:
    try:
        return today.replace(year=today.year - WINDOW_YEARS)
    except ValueError:
        return today.replace(year=today.year - WINDOW_YEARS, day=28)


def _uploaded(file: dict[str, Any]) -> date:
    return datetime.fromisoformat(file["upload_time_iso_8601"]).astimezone(UTC).date()


class Project:
    """The stable, unyanked releases of one project on PyPI."""

    def __init__(self, pypi: PyPI, name: str):
        self._pypi = pypi
        self.name = name
        self._files: dict[Version, tuple[str, list[dict[str, Any]]]] = {}
        for raw, files in pypi.get(name)["releases"].items():
            try:
                version = Version(raw)
            except InvalidVersion:
                continue
            files = [f for f in files if not f.get("yanked")]
            if files and not version.is_prerelease:
                self._files[version] = (raw, files)

    def window(self, today: date) -> list[Version]:
        """Returns the releases of each minor first released in the window, oldest
        first. When no minor is that new, it returns the releases of the newest one.
        """
        firsts: dict[tuple[int, int], date] = {}
        for version, (_, files) in self._files.items():
            key = (version.major, version.minor)
            day = min(_uploaded(f) for f in files)
            firsts[key] = min(firsts.get(key, day), day)
        minors = {k for k, d in firsts.items() if d >= _cutoff(today)}
        minors = minors or {max(firsts)}
        return sorted(v for v in self._files if (v.major, v.minor) in minors)

    def installs(self, version: Version, env: Environment) -> bool:
        """Returns whether the release has a wheel for env. A pure Python release also
        needs a wheel for each dependency it pins with ==.
        """
        raw, files = self._files.get(version, ("", []))
        wheels = [f["filename"] for f in files if env.supports(f["filename"])]
        if not wheels:
            return False
        if any(not w.endswith("-none-any.whl") for w in wheels):
            return True
        info = self._pypi.get(f"{self.name}/{raw}")["info"]
        for line in info.get("requires_dist") or []:
            req = Requirement(line)
            pins = [s.version for s in req.specifier if s.operator == "=="]
            if not pins or (req.marker and not req.marker.evaluate(env.markers())):
                continue
            if not self._pypi.project(req.name).installs(Version(pins[0]), env):
                return False
        return True

    def oldest(self, env: Environment, today: date) -> Version | None:
        """Returns the oldest release in the window with a wheel for env."""
        return next((v for v in self.window(today) if self.installs(v, env)), None)


def _environments(project: dict[str, Any]) -> list[Environment]:
    pythons = [
        m.group(1)
        for c in project.get("classifiers", [])
        if (m := _CLASSIFIER.match(c))
    ]
    return [Environment(p, platform) for p in pythons for platform in PLATFORMS]


def _describe(envs: list[Environment]) -> str:
    parts = []
    for python in sorted({e.python for e in envs}):
        names = [e.platform.name for e in envs if e.python == python]
        if len(names) == len(PLATFORMS):
            parts.append(f"Python {python}")
        else:
            parts.append(f"Python {python} on {', '.join(names)}")
    return "; ".join(parts)


def problems(project: dict[str, Any], pypi: PyPI, today: date) -> list[str]:
    """Returns each runtime floor that the SPEC 0 window or a missing wheel breaks."""
    found = []
    envs = _environments(project)
    for line in project.get("dependencies", []):
        req = Requirement(line)
        floors = [Version(s.version) for s in req.specifier if s.operator == ">="]
        if not floors:
            continue
        floor = max(floors)
        name = canonicalize_name(req.name)
        releases = pypi.project(name)
        limit = EXCEPTIONS.get(name)
        missing: list[Environment] = []
        above: dict[Version, list[Environment]] = {}
        for env in envs:
            if req.marker is not None and not req.marker.evaluate(env.markers()):
                continue
            if not releases.installs(floor, env):
                missing.append(env)
                continue
            oldest = releases.oldest(env, today)
            if oldest is None:
                continue
            allowed = max(oldest, limit) if limit is not None else oldest
            if (floor.major, floor.minor) > (allowed.major, allowed.minor):
                above.setdefault(allowed, []).append(env)
        if missing:
            found.append(f"{name} {floor} has no wheel for {_describe(missing)}")
        found.extend(
            f"{name}>={floor} is above the SPEC 0 window: use {allowed} for "
            f"{_describe(group)}"
            for allowed, group in sorted(above.items())
        )
    return found


def main(paths: list[str], fetch: Callable[[str], Any], today: date) -> int:
    pypi = PyPI(fetch)
    found = []
    try:
        for path in paths:
            text = Path(path).read_text(encoding="utf-8")
            project = tomllib.loads(text)["project"]
            found += [f"{path}: {p}" for p in problems(project, pypi, today)]
    except FetchError as err:
        print(f"::warning::Skipped the SPEC 0 floor check: {err}", file=sys.stderr)
        return 0
    for problem in found:
        print(f"::error::{problem}", file=sys.stderr)
    return 1 if found else 0


if __name__ == "__main__":
    paths = sys.argv[1:] or [f"{p}/pyproject.toml" for p in PYPROJECTS]
    sys.exit(main(paths, fetch_pypi, datetime.now(UTC).date()))
