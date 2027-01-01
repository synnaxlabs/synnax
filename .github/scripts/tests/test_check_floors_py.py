#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest

from check_floors_py import main, problems

INSTALLED = {"numpy": "2.3.2", "pandas": "2.3.3", "alamos": "0.0.0"}


class TestProblems:
    """Tests for finding dependencies that a lowest resolution lifted."""

    def test_should_accept_dependencies_at_their_floors(self) -> None:
        """Should pass when each installed version equals its floor."""
        deps = ["numpy>=2.3.2", "pandas>=2.3.3,<4"]
        assert problems(deps, INSTALLED.__getitem__) == []

    def test_should_reject_a_lifted_dependency(self) -> None:
        """Should name a dependency installed above its floor."""
        deps = ["numpy>=2.3.0"]
        assert problems(deps, INSTALLED.__getitem__) == [
            "numpy is 2.3.2, not its floor 2.3.0"
        ]

    def test_should_skip_a_dependency_with_no_floor(self) -> None:
        """Should skip a workspace dependency that sets no floor."""
        assert problems(["alamos"], INSTALLED.__getitem__) == []

    def test_should_skip_a_dependency_for_another_environment(self) -> None:
        """Should skip a dependency whose marker does not match this environment."""
        deps = ["numpy>=9.0.0; python_version < '3.0'"]
        assert problems(deps, INSTALLED.__getitem__) == []

    def test_should_compare_versions_not_strings(self) -> None:
        """Should treat 2.3.2 and 2.3.2.0 as the same version."""
        assert problems(["numpy>=2.3.2.0"], INSTALLED.__getitem__) == []


class TestMain:
    """Tests for checking a pyproject.toml against this environment."""

    def test_should_fail_on_a_lifted_dependency(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should exit 1 and print an error for a dependency above its floor."""
        path = tmp_path / "pyproject.toml"
        path.write_text(
            '[project]\ndependencies = ["pytest>=0.0.1"]\n', encoding="utf-8"
        )
        assert main(str(path)) == 1
        assert "pytest is " in capsys.readouterr().err

    def test_should_pass_with_no_dependencies(self, tmp_path: Path) -> None:
        """Should exit 0 for a project with no dependencies."""
        path = tmp_path / "pyproject.toml"
        path.write_text('[project]\nname = "empty"\n', encoding="utf-8")
        assert main(str(path)) == 0
