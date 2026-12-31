#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

from spec_only import is_spec, main, spec_only


class TestIsSpec:
    """Tests matching one path."""

    @pytest.mark.parametrize(
        "path",
        [
            "core/pkg/channel/channel_test.go",
            "driver/modbus/device_test.cpp",
            "console/src/range/slice.spec.ts",
            "pluto/src/button/Button.spec.tsx",
            "client/py/tests/test_channel.py",
        ],
    )
    def test_should_match_a_unit_test(self, path: str) -> None:
        assert is_spec(path)

    @pytest.mark.parametrize(
        "path",
        [
            "integration/framework/tests/test_watchdog.py",
            "integration/tests/console/label/label_lifecycle.py",
            "core/pkg/channel/channel.go",
            "client/py/synnax/testing.py",
            "client/py/tests/conftest.py",
            "console/src/range/slice.ts",
            "console/src/feature/project/sample.desktop.browser.spec.ts",
            "test_data.json",
        ],
    )
    def test_should_not_match_other_files(self, path: str) -> None:
        assert not is_spec(path)


class TestSpecOnly:
    """Tests deciding for a whole diff."""

    def test_should_be_true_for_only_unit_tests(self) -> None:
        assert spec_only(["core/a_test.go", "console/src/a.spec.ts"])

    def test_should_be_false_for_a_mixed_diff(self) -> None:
        assert not spec_only(["core/a_test.go", "core/a.go"])

    def test_should_be_false_for_an_empty_diff(self) -> None:
        assert not spec_only([])


class TestMain:
    """Tests the command line."""

    def test_should_print_false_without_a_base(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        main(["spec_only.py", ""])
        assert capsys.readouterr().out == "false\n"
