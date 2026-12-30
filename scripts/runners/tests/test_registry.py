#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from pathlib import Path

from registry import RunnerRegistry, known_runners


def bot() -> dict:
    return {"state": "running", "tags": {"RunnerOS": "ubuntu"}}


class TestRunnerRegistry:
    """Tests for the persisted runners and their labels."""

    def test_should_persist_names_across_instances(self, tmp_path: Path) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a": set(), "b": set()}, found={})
        RunnerRegistry(path).add({"c": set()}, found={})
        assert known_runners(path) == {"a", "b", "c"}
        assert RunnerRegistry(path).snapshot() == {"a", "b", "c"}

    def test_should_keep_the_labels_of_a_runner_github_no_longer_lists(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a": {"pool"}, "b": {"old"}}, found={})
        RunnerRegistry(path).add({"b": {"new"}}, found={})
        assert RunnerRegistry(path).labels() == {"a": {"pool"}, "b": {"new"}}

    def test_should_drop_the_old_name_of_a_renamed_instance(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add(
            {"old-i-0aaa": {"old"}, "b-i-0bbb": {"pool"}}, found={}
        )
        RunnerRegistry(path).add({"new-i-0aaa": {"new"}}, found={})
        assert RunnerRegistry(path).labels() == {
            "new-i-0aaa": {"new"},
            "b-i-0bbb": {"pool"},
        }

    def test_should_drop_the_short_name_of_an_instance_listed_under_its_full_id(
        self, tmp_path: Path
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({"old-i-0aaa": {"old"}}, found={"i-0aaa1": bot()})
        registry.add({"new-i-0aaa1": {"new"}}, found={"i-0aaa1": bot()})
        assert registry.labels() == {"new-i-0aaa1": {"new"}}

    def test_should_keep_a_short_name_that_matches_another_instance(
        self, tmp_path: Path
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        found = {"i-0aaa1": bot(), "i-0aaa2": bot()}
        registry.add({"a-i-0aaa": {"pool"}}, found=found)
        registry.add({"b-i-0aaa2": {"pool"}}, found=found)
        assert registry.snapshot() == {"a-i-0aaa", "b-i-0aaa2"}

    def test_should_read_a_file_of_names(self, tmp_path: Path) -> None:
        path = tmp_path / "registry.json"
        path.write_text(json.dumps(["a", "b"]))
        assert RunnerRegistry(path).labels() == {"a": set(), "b": set()}

    def test_should_leave_no_partial_file(self, tmp_path: Path) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a": set()}, found={})
        assert [p.name for p in tmp_path.iterdir()] == ["registry.json"]

    def test_should_start_empty_without_a_file(self, tmp_path: Path) -> None:
        assert known_runners(tmp_path / "registry.json") == set()
