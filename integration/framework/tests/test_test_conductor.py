#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

from framework.models import DEFAULT_OPTIONS
from framework.target_filter import TargetFilter
from framework.test_conductor import parse_args, run_options, target_filter


class TestRunOptions:
    def test_binaries(self) -> None:
        """Should hand the Core and Driver binaries to test cases."""
        args = parse_args(["--core-binary", "core", "--driver-binary", "driver"])
        options = run_options(args)
        assert options.core_binary == Path("core")
        assert options.driver_binary == Path("driver")

    def test_skewed_binaries(self) -> None:
        """Should hand the release-stamped Driver and next-minor Core to test cases."""
        args = parse_args(
            ["--release-driver-binary", "driver", "--next-core-binary", "core"]
        )
        options = run_options(args)
        assert options.release_driver_binary == Path("driver")
        assert options.next_core_binary == Path("core")

    def test_defaults(self) -> None:
        """Should match the options of a run with no flags."""
        assert run_options(parse_args([])) == DEFAULT_OPTIONS


class TestTargetFilter:
    def test_no_arguments(self) -> None:
        """Should select every test when no target or filter is given."""
        assert target_filter(parse_args([])) == TargetFilter()

    def test_target_filter_and_exclude(self) -> None:
        """Should keep the case filter of the target next to -f and -x."""
        args = parse_args(["driver/ni", "-f", "Read", "-x", "Slow,Flaky"])
        assert target_filter(args) == TargetFilter(
            file_filter=["driver"],
            case_filter=["ni"],
            flag_filter=["read"],
            exclude=["slow", "flaky"],
        )
