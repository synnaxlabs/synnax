#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Tests which rows of test.py.yaml check types."""

import re
from pathlib import Path

import pytest
import yaml

WORKFLOW = Path(__file__).parents[2] / "workflows" / "test.py.yaml"


def checks(os: str, arch: str, *inputs: str) -> bool:
    """Returns True if the row on os and arch checks types in a run with inputs on."""
    steps = yaml.safe_load(WORKFLOW.read_text())["jobs"]["test"]["steps"]
    condition = next(s["if"] for s in steps if s["name"] == "Check types")
    condition = condition.replace("runner.os", repr(os)).replace(
        "runner.arch", repr(arch)
    )
    condition = re.sub(r"inputs\.(\w+)", lambda m: str(m.group(1) in inputs), condition)
    condition = condition.replace("||", " or ").replace("&&", " and ")
    condition = re.sub(r"!(?!=)", " not ", condition)
    return bool(eval(" ".join(condition.split()), {"__builtins__": {}}))


class TestTypeCheckRows:
    """Tests the condition of the Check types step."""

    @pytest.mark.parametrize(
        ("os", "arch", "inputs", "expected"),
        [
            ("Linux", "X64", [], True),
            ("Linux", "ARM64", ["ubuntu"], True),
            ("macOS", "ARM64", ["macos", "macos_intel"], True),
            ("macOS", "X64", ["macos", "macos_intel"], False),
            ("macOS", "X64", ["macos_intel"], True),
            ("Windows", "X64", ["windows", "windows_arm"], True),
            ("Windows", "ARM64", ["windows", "windows_arm"], False),
            ("Windows", "ARM64", ["windows_arm"], True),
        ],
    )
    def test_should_check_the_stubs_of_each_os_on_one_architecture(
        self, os: str, arch: str, inputs: list[str], expected: bool
    ) -> None:
        assert checks(os, arch, *inputs) == expected

    @pytest.mark.parametrize("os", ["Linux", "macOS", "Windows"])
    def test_should_not_check_a_lowest_run(self, os: str) -> None:
        assert not checks(os, "X64", "lowest")
