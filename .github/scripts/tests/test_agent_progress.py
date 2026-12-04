#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
import sys
from pathlib import Path

import pytest

from agent_progress import Progress, exists, load, start

SCRIPT = Path(__file__).parent.parent / "agent_progress.py"


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    for path in ("core/pkg/a.go", "core/pkg/b.go", "core/main.go", "x/go/x.go"):
        (tmp_path / path).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / path).write_text("package x\n")
    return tmp_path


class TestLoad:
    """Tests for reading the progress file of the last run."""

    def test_should_read_both_lists(self, tmp_path: Path) -> None:
        path = tmp_path / "progress.json"
        path.write_text(json.dumps({"done": ["a"], "not_reached": ["b", " "]}))
        assert load(path) == Progress(done=["a"], not_reached=["b"])

    def test_should_treat_a_missing_file_as_a_first_run(self, tmp_path: Path) -> None:
        assert load(tmp_path / "progress.json") == Progress()
        assert load(None) == Progress()

    @pytest.mark.parametrize(
        "text", ["{", "[]", '{"done": "a"}', '{"not_reached": [1, null]}']
    )
    def test_should_treat_a_bad_file_as_a_first_run(
        self, tmp_path: Path, text: str
    ) -> None:
        path = tmp_path / "progress.json"
        path.write_text(text)
        assert load(path) == Progress()


class TestExists:
    """Tests for dropping the entries that name no path."""

    def test_should_find_files_and_directories(self, repo: Path) -> None:
        assert exists(repo, "core/pkg/a.go")
        assert exists(repo, "core/pkg")
        assert not exists(repo, "core/pkg/gone.go")

    def test_should_read_a_star_as_the_files_of_a_directory(self, repo: Path) -> None:
        assert exists(repo, "core/*")
        assert not exists(repo, "core/main.go/*")
        assert not exists(repo, "gone/*")

    def test_should_reject_paths_outside_the_repository(self, repo: Path) -> None:
        assert not exists(repo, "/etc")
        assert not exists(repo, "../x")


class TestStart:
    """Tests for the entries a run starts with."""

    def test_should_list_the_existing_entries_not_reached(self, repo: Path) -> None:
        progress = Progress(
            done=["core/main.go"],
            not_reached=["core/pkg", "deleted/a.go", "x/go/x.go", "core/pkg"],
        )
        assert start(progress, repo) == ["core/pkg", "x/go/x.go"]

    def test_should_start_from_nothing_on_a_first_run(self, repo: Path) -> None:
        assert start(Progress(), repo) == []

    def test_should_keep_the_unit_order_on_a_first_run(self, repo: Path) -> None:
        assert start(Progress(), repo, ["b", "a", "c"]) == ["b", "a", "c"]

    def test_should_rotate_the_units(self, repo: Path) -> None:
        """Should put the units not reached first, the new ones next, and the done
        ones last."""
        progress = Progress(done=["a", "b"], not_reached=["d", "c"])
        assert start(progress, repo, ["a", "b", "c", "d", "e"]) == [
            "d",
            "c",
            "e",
            "a",
            "b",
        ]

    def test_should_drop_entries_that_are_no_longer_units(self, repo: Path) -> None:
        progress = Progress(done=["a", "gone"], not_reached=["old", "b"])
        assert start(progress, repo, ["a", "b"]) == ["b", "a"]

    def test_should_count_an_entry_in_both_lists_as_not_reached(
        self, repo: Path
    ) -> None:
        progress = Progress(done=["a", "b"], not_reached=["b"])
        assert start(progress, repo, ["a", "b"]) == ["b", "a"]


class TestMain:
    """Tests for the command line."""

    def test_should_print_one_entry_per_line(self, repo: Path, tmp_path: Path) -> None:
        previous = tmp_path / "progress.json"
        previous.write_text(json.dumps({"done": ["a"], "not_reached": ["b"]}))
        units = tmp_path / "units.txt"
        units.write_text("a\n\nb\nc\n")
        out = subprocess.run(
            [sys.executable, SCRIPT, "start", "--previous", previous, "--units", units],
            check=True,
            capture_output=True,
            text=True,
            cwd=repo,
        ).stdout
        assert out == "b\nc\na\n"

    def test_should_run_with_no_previous_file(self, repo: Path) -> None:
        out = subprocess.run(
            [sys.executable, SCRIPT, "start", "--previous", "missing.json"],
            check=True,
            capture_output=True,
            text=True,
            cwd=repo,
        ).stdout
        assert out == ""
