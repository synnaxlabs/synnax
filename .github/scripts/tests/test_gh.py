#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from typing import Any

import pytest

import gh


class TestApi:
    @pytest.fixture
    def calls(self, monkeypatch: pytest.MonkeyPatch) -> list[list[str]]:
        calls: list[list[str]] = []

        def run(args: list[str], **kwargs: Any) -> subprocess.CompletedProcess[str]:
            calls.append(args)
            return subprocess.CompletedProcess(args, 0, stdout="sha\n")

        monkeypatch.setattr(subprocess, "run", run)
        return calls

    def test_should_call_the_api_through_gh_api_sh(
        self, calls: list[list[str]]
    ) -> None:
        assert gh.api("repos/o/r/pulls/1") == "sha\n"
        assert calls[0][0].endswith("gh_api.sh")
        assert calls[0][1:] == ["repos/o/r/pulls/1"]

    def test_should_call_gh_api_without_retries(self, calls: list[list[str]]) -> None:
        assert gh.api("graphql", retry=False) == "sha\n"
        assert calls == [["gh", "api", "graphql"]]
