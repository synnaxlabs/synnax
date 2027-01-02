#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH, stub_env, write_stubs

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


@pytest.mark.parametrize(
    ("token", "seen"), [("rerun-token", "rerun-token"), (None, "job-token")]
)
def test_api_should_send_the_given_token_as_gh_token(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, token: str | None, seen: str
) -> None:
    fake = FakeGH(tmp_path)
    fake.serve("api */rerun-failed-jobs", {})
    # A shim in front of the fake gh records the GH_TOKEN of each call.
    tokens = tmp_path / "tokens"
    shim = (
        f'#!/usr/bin/env bash\nprintf "%s\\n" "$GH_TOKEN" >> "{tokens}"\n'
        f'exec "{fake.bin_dir}/gh" "$@"\n'
    )
    shim_dir = write_stubs(tmp_path / "shim", {"gh": shim})
    monkeypatch.setenv("PATH", stub_env(shim_dir)["PATH"])
    monkeypatch.setenv("GH_TOKEN", "job-token")
    gh.api("repos/o/r/actions/runs/7/rerun-failed-jobs", retry=False, token=token)
    assert tokens.read_text().splitlines() == [seen]
    assert fake.calls() == [["api", "repos/o/r/actions/runs/7/rerun-failed-jobs"]]
