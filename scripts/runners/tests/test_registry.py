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

FOUND: dict[str, dict] = {"i-0aaa": {}, "i-0bbb": {}, "i-0ccc": {}}


class TestRunnerRegistry:
    """Tests for the persisted runners and their labels."""

    def test_should_persist_names_across_instances(self, tmp_path: Path) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a-i-0aaa": set(), "b-i-0bbb": set()}, found=FOUND)
        RunnerRegistry(path).add({"c-i-0ccc": set()}, found=FOUND)
        assert known_runners(path) == {"a-i-0aaa", "b-i-0bbb", "c-i-0ccc"}
        assert RunnerRegistry(path).snapshot() == {"a-i-0aaa", "b-i-0bbb", "c-i-0ccc"}

    def test_should_keep_the_labels_of_a_runner_github_no_longer_lists(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add(
            {"a-i-0aaa": {"pool"}, "b-i-0bbb": {"old"}}, found=FOUND
        )
        RunnerRegistry(path).add({"b-i-0bbb": {"new"}}, found=FOUND)
        assert RunnerRegistry(path).labels() == {
            "a-i-0aaa": {"pool"},
            "b-i-0bbb": {"new"},
        }

    def test_should_drop_the_old_name_of_a_renamed_instance(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add(
            {"old-i-0aaa": {"old"}, "b-i-0bbb": {"pool"}}, found=FOUND
        )
        RunnerRegistry(path).add({"new-i-0aaa": {"new"}}, found=FOUND)
        assert RunnerRegistry(path).labels() == {
            "new-i-0aaa": {"new"},
            "b-i-0bbb": {"pool"},
        }

    def test_should_forget_a_runner_whose_instance_is_gone(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a-i-0aaa": set(), "b-i-0bbb": set()}, found=FOUND)
        RunnerRegistry(path).add({}, found={"i-0bbb": {}})
        assert RunnerRegistry(path).snapshot() == {"b-i-0bbb"}

    def test_should_keep_a_listed_runner_whose_instance_is_gone(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a-i-0aaa": set()}, found={})
        assert RunnerRegistry(path).snapshot() == {"a-i-0aaa"}

    def test_should_forget_a_runner_with_no_instance_that_github_no_longer_lists(
        self, tmp_path: Path
    ) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"mac-1": set(), "mac-2": set()}, found=FOUND)
        RunnerRegistry(path).add({"mac-1": set()}, found=FOUND)
        assert RunnerRegistry(path).snapshot() == {"mac-1"}

    def test_should_read_a_file_of_names(self, tmp_path: Path) -> None:
        path = tmp_path / "registry.json"
        path.write_text(json.dumps(["a", "b"]))
        assert RunnerRegistry(path).labels() == {"a": set(), "b": set()}

    def test_should_leave_no_partial_file(self, tmp_path: Path) -> None:
        path = tmp_path / "registry.json"
        RunnerRegistry(path).add({"a": set()}, found=FOUND)
        assert [p.name for p in tmp_path.iterdir()] == ["registry.json"]

    def test_should_start_empty_without_a_file(self, tmp_path: Path) -> None:
        assert known_runners(tmp_path / "registry.json") == set()
