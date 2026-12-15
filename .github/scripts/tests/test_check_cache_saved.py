#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import FakeGH

GITHUB = Path(__file__).resolve().parents[2]
SCRIPT = GITHUB / "scripts" / "check_cache_saved.sh"
KEY = "go-fix-linux-core-" + "a" * 64 + "-49328107596"
CACHES = "api */actions/caches*"
GB = 1_000_000_000


def caches(*keys: str) -> dict[str, Any]:
    return {"actions_caches": [{"key": k} for k in keys]}


class Harness:
    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GH_REPO": "synnaxlabs/synnax",
            "CACHE_CHECK_WAIT": "0",
        }
        self.store(used_gb=40, limit_gb=100)

    def store(self, *, used_gb: float, limit_gb: int) -> None:
        usage = {"active_caches_size_in_bytes": int(used_gb * GB)}
        self.gh.serve("api */cache/usage", usage)
        self.gh.serve("api */cache/storage-limit", {"max_cache_size_gb": limit_gb})

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), KEY], env=self.env, capture_output=True, text=True
        )

    def list_calls(self) -> int:
        return sum(1 for c in self.gh.calls() if "/actions/caches?" in c[1])


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestCheckCacheSaved:
    def test_should_pass_when_main_lists_the_cache(self, harness: Harness) -> None:
        harness.gh.serve(CACHES, caches(KEY))
        result = harness.run()
        assert result.returncode == 0
        assert harness.list_calls() == 1

    def test_should_pass_when_the_list_shows_the_cache_on_a_later_try(
        self, harness: Harness
    ) -> None:
        harness.gh.serve_each(CACHES, caches(), caches(), caches(KEY))
        result = harness.run()
        assert result.returncode == 0
        assert harness.list_calls() == 3
        assert "try 2 of 5" in result.stdout

    def test_should_not_count_a_cache_whose_key_only_starts_with_the_key(
        self, harness: Harness
    ) -> None:
        harness.gh.serve(CACHES, caches(KEY + "-2"))
        result = harness.run()
        assert result.returncode == 1

    def test_should_fail_after_the_last_try_when_the_store_has_room(
        self, harness: Harness
    ) -> None:
        harness.gh.serve(CACHES, caches())
        result = harness.run()
        assert result.returncode == 1
        assert harness.list_calls() == 5
        assert f"::error::No cache saved under {KEY}" in result.stdout

    def test_should_only_warn_when_the_store_is_full(self, harness: Harness) -> None:
        harness.gh.serve(CACHES, caches())
        harness.store(used_gb=96.5, limit_gb=100)
        result = harness.run()
        assert result.returncode == 0
        assert "::warning::" in result.stdout
        assert "holds 96 of 100 GB" in result.stdout
        assert "::error::" not in result.stdout

    def test_should_fail_when_the_list_call_fails(self, harness: Harness) -> None:
        harness.gh.fail(CACHES, "HTTP 403: rate limit exceeded")
        result = harness.run()
        assert result.returncode != 0
        assert harness.list_calls() == 1


class TestSaveCacheAction:
    def test_should_check_the_save_with_the_script(self) -> None:
        action = GITHUB / "actions" / "save-cache" / "action.yaml"
        steps = yaml.safe_load(action.read_text())["runs"]["steps"]
        [check] = [s for s in steps if s["name"] == "Check that the cache saved"]
        assert "scripts/check_cache_saved.sh" in check["run"]
        assert check["env"]["KEY"] == "${{ inputs.key }}"
