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

from check_client_includes_cpp import check, main

UMBRELLA = '#include "client/cpp/synnax.h"\n'


def write(root: Path, files: dict[str, str]) -> None:
    for name, source in files.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(source)


class TestCheck:
    """Tests which files the check reports."""

    def test_should_report_a_file_that_does_not_use_the_client(
        self, tmp_path: Path
    ) -> None:
        write(tmp_path, {"driver/a/a.h": UMBRELLA + "synnax::channel::Key k;\n"})
        assert check(tmp_path) == ["driver/a/a.h"]

    def test_should_accept_a_file_that_names_the_client(self, tmp_path: Path) -> None:
        write(tmp_path, {"driver/a.cpp": UMBRELLA + "synnax::Synnax client(cfg);\n"})
        assert check(tmp_path) == []

    def test_should_accept_a_file_that_calls_through_the_client(
        self, tmp_path: Path
    ) -> None:
        write(
            tmp_path,
            {"arc/cpp/a.h": UMBRELLA + "ctx->client->channels.retrieve(k);\n"},
        )
        assert check(tmp_path) == []

    def test_should_ignore_files_outside_the_driver_and_arc(
        self, tmp_path: Path
    ) -> None:
        write(tmp_path, {"client/cpp/a.h": UMBRELLA, "driver/a.py": UMBRELLA})
        assert check(tmp_path) == []

    def test_should_ignore_files_without_the_include(self, tmp_path: Path) -> None:
        write(tmp_path, {"driver/a.h": '#include "client/cpp/channel/channel.h"\n'})
        assert check(tmp_path) == []


class TestMain:
    """Tests the exit code and the output of the check."""

    def test_should_fail_and_name_each_file(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        write(tmp_path, {"driver/a.h": UMBRELLA})
        assert main(tmp_path) == 1
        assert capsys.readouterr().out.startswith("driver/a.h: includes")

    def test_should_pass_with_no_finding(self, tmp_path: Path) -> None:
        (tmp_path / "driver").mkdir()
        assert main(tmp_path) == 0
