#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess

import pytest

from check_macos_floor import main, problems


def build(minos: str) -> str:
    """Returns the vtool -show-build output of one architecture."""
    return f"""driver:
Load command 11
      cmd LC_BUILD_VERSION
  cmdsize 32
 platform MACOS
    minos {minos}
      sdk 27.3
   ntools 1
     tool LD
  version 27200.0
"""


class TestProblems:
    """Tests for finding why a binary misses the macOS floor."""

    @pytest.mark.parametrize("minos", ["13.3", "13.0", "11.0", "9.10"])
    def test_should_accept_a_target_at_or_below_the_floor(self, minos: str) -> None:
        """Should pass a target at or below 13.3, compared as numbers."""
        assert problems(build(minos)) == []

    @pytest.mark.parametrize("minos", ["27.2", "14.0", "13.10", "13.3.1"])
    def test_should_reject_a_target_above_the_floor(self, minos: str) -> None:
        """Should name the version of a target above 13.3."""
        assert problems(build(minos)) == [
            f"targets macOS {minos}, newer than the 13.3 floor"
        ]

    def test_should_check_each_architecture(self) -> None:
        """Should fail a universal binary when one architecture is above the floor."""
        assert problems(build("27.2") + build("11.0")) == [
            "targets macOS 27.2, newer than the 13.3 floor"
        ]

    def test_should_reject_a_binary_with_no_version(self) -> None:
        """Should fail when vtool shows no minimum version."""
        assert problems("driver:\n") == ["states no minimum macOS version"]


class TestMain:
    """Tests for checking binaries through vtool."""

    @pytest.fixture(autouse=True)
    def fake_vtool(self, monkeypatch: pytest.MonkeyPatch) -> None:
        """Answers vtool for a binary that is named after its minos."""

        def check_output(args: list[str], text: bool) -> str:
            assert args[:2] == ["vtool", "-show-build"]
            assert text
            return build(args[2])

        monkeypatch.setattr(subprocess, "check_output", check_output)

    def test_should_pass_binaries_at_the_floor(self) -> None:
        """Should exit 0 when no binary is above the floor."""
        assert main(["13.3", "11.0"]) == 0

    def test_should_name_each_binary_above_the_floor(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should check every binary, exit 1, and name each failure on stderr."""
        assert main(["27.2", "13.3", "15.0"]) == 1
        assert capsys.readouterr().err == (
            "27.2 targets macOS 27.2, newer than the 13.3 floor\n"
            "15.0 targets macOS 15.0, newer than the 13.3 floor\n"
        )

    def test_should_refuse_no_binaries(self) -> None:
        """Should exit 2, so a step that names no file does not pass."""
        assert main([]) == 2
