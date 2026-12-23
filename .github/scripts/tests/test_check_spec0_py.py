#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
from datetime import date
from pathlib import Path
from typing import Any

import pytest

import check_spec0_py
from check_spec0_py import (
    PLATFORMS,
    Environment,
    FetchError,
    PyPI,
    fetch_pypi,
    main,
    problems,
)

TODAY = date(2026, 12, 13)
WINDOWED = ("fast", "pure", "old", "gone", "empty")
WHEEL_PLATFORMS = (
    "manylinux_2_17_x86_64.manylinux2014_x86_64",
    "manylinux_2_17_aarch64.manylinux2014_aarch64",
    "macosx_11_0_arm64",
    "macosx_10_13_x86_64",
    "win_amd64",
)


def _compiled(
    name: str, version: str, day: str, pythons: tuple[str, ...], *, arm: bool = False
) -> list[dict[str, Any]]:
    platforms = WHEEL_PLATFORMS + (("win_arm64",) if arm else ())
    names = [f"{name}-{version}.tar.gz"] + [
        f"{name}-{version}-cp{py}-cp{py}-{p}.whl" for py in pythons for p in platforms
    ]
    return [{"filename": f, "upload_time_iso_8601": f"{day}T12:00:00Z"} for f in names]


def _pure(name: str, version: str, day: str) -> list[dict[str, Any]]:
    filename = f"{name}-{version}-py3-none-any.whl"
    return [{"filename": filename, "upload_time_iso_8601": f"{day}T12:00:00Z"}]


@pytest.fixture
def index() -> dict[str, Any]:
    """A PyPI index whose window, for TODAY, starts on 2024-12-13."""
    yanked = _compiled("fast", "1.1.2", "2025-06-01", ("313", "314"), arm=True)
    for file in yanked:
        file["yanked"] = True
    return {
        # 1.0 is older than the window. 1.1 has no Windows ARM wheel, and 1.1.1 is its
        # first release with a 3.14 wheel.
        "fast": {
            "releases": {
                "1.0.0": _compiled("fast", "1.0.0", "2024-01-10", ("313",), arm=True),
                "1.1.0": _compiled("fast", "1.1.0", "2025-03-01", ("313",)),
                "1.1.1": _compiled("fast", "1.1.1", "2025-05-01", ("313", "314")),
                "1.1.2": yanked,
                "1.2.0rc1": _compiled("fast", "1.2.0rc1", "2026-02-01", ("313",)),
                "1.2.0": _compiled(
                    "fast", "1.2.0", "2026-03-01", ("313", "314"), arm=True
                ),
                "1.3.0": [],
                "not-a-version": _pure("fast", "x", "2025-01-01"),
            }
        },
        # A pure Python project that pins a compiled core with ==.
        "pure": {
            "releases": {
                "2.0.0": _pure("pure", "2.0.0", "2025-01-10"),
                "2.1.0": _pure("pure", "2.1.0", "2025-06-01"),
            }
        },
        "pure/2.0.0": {
            "info": {
                "requires_dist": ["pure-core==1.0.0", "dev-only==9.9; extra == 'dev'"]
            }
        },
        "pure/2.1.0": {"info": {"requires_dist": ["pure-core==1.1.0", "other>=4"]}},
        "pure-core": {
            "releases": {
                "1.0.0": _compiled(
                    "pure_core", "1.0.0", "2025-01-05", ("313",), arm=True
                ),
                "1.1.0": _compiled(
                    "pure_core", "1.1.0", "2025-05-30", ("313", "314"), arm=True
                ),
            }
        },
        # No minor is new enough, so its newest minor is the window.
        "old": {
            "releases": {
                "0.8.0": _pure("old", "0.8.0", "2022-01-01"),
                "0.9.0": _pure("old", "0.9.0", "2023-01-01"),
                "0.9.1": _pure("old", "0.9.1", "2025-07-01"),
            }
        },
        "old/0.8.0": {"info": {"requires_dist": None}},
        # Its window has no wheel for Python 3.13.
        "gone": {
            "releases": {
                "1.0.0": _compiled("gone", "1.0.0", "2023-01-01", ("313",), arm=True),
                "2.0.0": _compiled("gone", "2.0.0", "2025-06-01", ("314",), arm=True),
            }
        },
        "empty": {"releases": {"0.1.0": []}},
        "old/0.9.0": {"info": {}},
    }


@pytest.fixture
def pypi(index: dict[str, Any]) -> PyPI:
    return PyPI(index.__getitem__)


def _project(*deps: str, pythons: tuple[str, ...] = ("3.13", "3.14")) -> dict[str, Any]:
    classifiers = [f"Programming Language :: Python :: {p}" for p in pythons]
    return {"classifiers": classifiers, "dependencies": list(deps)}


class TestProblems:
    """Tests for checking runtime floors against the SPEC 0 window."""

    def test_should_accept_floors_at_the_window(self, pypi: PyPI) -> None:
        """Should pass the oldest releases in the window that have wheels."""
        project = _project(
            "fast>=1.1.1; platform_machine != 'ARM64'",
            "fast>=1.2.0; platform_machine == 'ARM64'",
        )
        assert problems(project, pypi, TODAY, WINDOWED) == []

    def test_should_accept_a_patch_above_the_oldest_minor(self, pypi: PyPI) -> None:
        """Should compare minors, so 1.1.1 is in the window on Python 3.13."""
        project = _project(
            "fast>=1.1.1; platform_machine != 'ARM64'", pythons=("3.13",)
        )
        assert problems(project, pypi, TODAY, WINDOWED) == []

    def test_should_reject_a_floor_above_the_window(self, pypi: PyPI) -> None:
        """Should name the floor to use, grouped by Python and platform."""
        project = _project("fast>=1.2.0; platform_machine != 'ARM64'")
        assert problems(project, pypi, TODAY, WINDOWED) == [
            "fast>=1.2.0 is above the SPEC 0 window: use 1.1.0 for Python 3.13 on "
            "Linux x86_64, Linux ARM, macOS ARM, macOS x86_64, Windows x64",
            "fast>=1.2.0 is above the SPEC 0 window: use 1.1.1 for Python 3.14 on "
            "Linux x86_64, Linux ARM, macOS ARM, macOS x86_64, Windows x64",
        ]

    def test_should_reject_a_floor_with_no_wheel(self, pypi: PyPI) -> None:
        """Should reject a floor that has no wheel for a supported environment."""
        project = _project("fast>=1.1.0; platform_machine != 'ARM64'")
        assert problems(project, pypi, TODAY, WINDOWED) == [
            "fast 1.1.0 has no wheel for Python 3.14 on Linux x86_64, Linux ARM, "
            "macOS ARM, macOS x86_64, Windows x64"
        ]

    def test_should_skip_yanked_and_pre_releases(self, pypi: PyPI) -> None:
        """Should not count a yanked release or a candidate as a Windows ARM wheel."""
        project = _project("fast>=1.1.2; platform_machine == 'ARM64'")
        assert problems(project, pypi, TODAY, WINDOWED) == [
            "fast 1.1.2 has no wheel for Python 3.13 on Windows ARM; Python 3.14 on "
            "Windows ARM"
        ]

    def test_should_follow_the_pins_of_a_pure_release(self, pypi: PyPI) -> None:
        """Should skip a pure release whose pinned core has no wheel for Python."""
        assert (
            problems(_project("pure>=2.1.0", pythons=("3.14",)), pypi, TODAY, WINDOWED)
            == []
        )
        assert problems(
            _project("pure>=2.1.0", pythons=("3.13",)), pypi, TODAY, WINDOWED
        ) == ["pure>=2.1.0 is above the SPEC 0 window: use 2.0.0 for Python 3.13"]

    def test_should_use_the_newest_minor_when_none_is_new(self, pypi: PyPI) -> None:
        """Should accept the newest minor when no minor is in the window."""
        assert problems(_project("old>=0.9.0"), pypi, TODAY, WINDOWED) == []
        assert problems(_project("old>=0.8.0"), pypi, TODAY, WINDOWED) == []

    def test_should_skip_an_environment_the_window_has_no_wheel_for(
        self, pypi: PyPI
    ) -> None:
        """Should accept an older floor when no release in the window installs."""
        assert (
            problems(_project("gone>=1.0.0", pythons=("3.13",)), pypi, TODAY, WINDOWED)
            == []
        )

    def test_should_reject_a_project_with_no_files(self, pypi: PyPI) -> None:
        """Should report a floor whose project has no released files."""
        assert problems(
            _project("empty>=0.1.0", pythons=("3.13",)), pypi, TODAY, WINDOWED
        ) == ["empty 0.1.0 has no wheel for Python 3.13"]

    def test_should_move_a_leap_day_window_start(self, pypi: PyPI) -> None:
        """Should start the window on February 28 when today is February 29."""
        project = _project("old>=0.9.0", pythons=("3.13",))
        assert problems(project, pypi, date(2028, 2, 29), WINDOWED) == []

    def test_should_accept_a_new_floor_outside_the_window_rule(
        self, pypi: PyPI
    ) -> None:
        """Should accept the newest release of a dependency that is not windowed."""
        assert problems(_project("fast>=1.2.0"), pypi, TODAY, ()) == []

    def test_should_require_a_wheel_outside_the_window_rule(self, pypi: PyPI) -> None:
        """Should reject a missing wheel of a dependency that is not windowed."""
        project = _project("fast>=1.1.1", pythons=("3.14",))
        assert problems(project, pypi, TODAY, ()) == [
            "fast 1.1.1 has no wheel for Python 3.14 on Windows ARM"
        ]

    def test_should_window_numpy_and_pandas_by_default(self) -> None:
        """Should keep the default window rule to NumPy and pandas."""
        assert {"numpy", "pandas"} == check_spec0_py.WINDOWED

    def test_should_skip_a_dependency_with_no_floor(self, pypi: PyPI) -> None:
        """Should skip a workspace dependency that sets no floor."""
        assert problems(_project("alamos"), pypi, TODAY, WINDOWED) == []


class TestEnvironment:
    """Tests for matching wheel tags to a Python and a platform."""

    @pytest.mark.parametrize(
        ("filename", "supported"),
        [
            ("a-1-cp313-cp313-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", True),
            ("a-1-cp313-cp313t-manylinux_2_17_x86_64.whl", False),
            ("a-1-cp314-cp314-manylinux_2_17_x86_64.whl", False),
            ("a-1-cp311-abi3-manylinux_2_17_x86_64.whl", True),
            ("a-1-cp313-cp313-musllinux_1_2_x86_64.whl", False),
            ("a-1-cp313-cp313-manylinux_2_17_aarch64.whl", False),
            ("a-1-py3-none-any.whl", True),
            ("a-1.tar.gz", False),
        ],
    )
    def test_should_match_linux_wheels(self, filename: str, supported: bool) -> None:
        """Should match only wheels for CPython 3.13 on Linux x86_64."""
        assert Environment("3.13", PLATFORMS[0]).supports(filename) is supported

    def test_should_match_a_universal_macos_wheel(self) -> None:
        """Should match a universal2 wheel on both macOS platforms."""
        filename = "a-1-cp313-cp313-macosx_10_13_universal2.whl"
        macs = [p for p in PLATFORMS if p.sys_platform == "darwin"]
        assert all(Environment("3.13", p).supports(filename) for p in macs)


class TestMain:
    """Tests for checking pyproject files and reading PyPI."""

    def test_should_read_each_path_once(self, index: dict[str, Any]) -> None:
        """Should fetch each PyPI path once across dependencies and environments."""
        paths: list[str] = []

        def fetch(path: str) -> Any:
            paths.append(path)
            return index[path]

        pypi = PyPI(fetch)
        problems(_project("pure>=2.0.0", "pure>=2.0.0; os_name == 'nt'"), pypi, TODAY)
        assert sorted(paths) == sorted(set(paths))

    def test_should_fail_on_a_finding(
        self,
        index: dict[str, Any],
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should exit 1 and print an error for each finding."""
        path = tmp_path / "pyproject.toml"
        path.write_text(
            "[project]\n"
            'classifiers = ["Programming Language :: Python :: 3.13"]\n'
            'dependencies = ["fast>=1.1.0"]\n',
            encoding="utf-8",
        )
        assert main([str(path)], index.__getitem__, TODAY) == 1
        assert "::error::" in capsys.readouterr().err

    def test_should_skip_with_a_warning_when_pypi_fails(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should pass with a warning when PyPI cannot be read."""
        path = tmp_path / "pyproject.toml"
        path.write_text('[project]\ndependencies = ["fast>=1.0.0"]\n', encoding="utf-8")

        def fetch(path: str) -> Any:
            raise FetchError("cannot read fast")

        assert main([str(path)], fetch, TODAY) == 0
        assert "::warning::" in capsys.readouterr().err


class TestFetchPyPI:
    """Tests for reading the PyPI JSON API."""

    def test_should_retry_a_dropped_connection(self) -> None:
        """Should retry after a reset while reading, then return the JSON."""
        calls: list[str] = []
        sleeps: list[float] = []

        def urlopen(url: str, timeout: float) -> io.BytesIO:
            calls.append(url)
            if len(calls) == 1:
                raise ConnectionResetError("reset")
            return io.BytesIO(json.dumps({"releases": {}}).encode())

        assert fetch_pypi("fast", urlopen, sleeps.append) == {"releases": {}}
        assert calls == ["https://pypi.org/pypi/fast/json"] * 2
        assert sleeps == [1]

    def test_should_raise_a_fetch_error_after_the_last_attempt(self) -> None:
        """Should turn a read error that persists into a FetchError."""

        def urlopen(url: str, timeout: float) -> io.BytesIO:
            return io.BytesIO(b"not json")

        with pytest.raises(FetchError, match="cannot read"):
            fetch_pypi("fast", urlopen, lambda _: None)
