#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import subprocess
import sys
from datetime import date
from pathlib import Path
from typing import Any, ClassVar

import pytest

from agent_progress import (
    STOPS,
    Progress,
    days,
    exists,
    failed_jobs,
    latest_run,
    load,
    merge,
    pack,
    packages,
    plan,
    read_posted,
    slices,
    start,
    step_summary,
    summary,
    unfinished,
    week,
    weekday,
)

SCRIPT = Path(__file__).parent.parent / "agent_progress.py"


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    for path in ("core/pkg/a.go", "core/pkg/b.go", "core/main.go", "x/go/x.go"):
        (tmp_path / path).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / path).write_text("package x\n")
    return tmp_path


def run(*args: str | Path, cwd: Path, **env: str) -> str:
    return subprocess.run(
        [sys.executable, SCRIPT, *args],
        check=True,
        capture_output=True,
        text=True,
        cwd=cwd,
        env={**os.environ, **env},
    ).stdout


class TestLoad:
    """Tests for reading a progress file."""

    def test_should_read_both_lists(self, tmp_path: Path) -> None:
        path = tmp_path / "progress.json"
        path.write_text(json.dumps({"done": ["a"], "not_reached": ["b", " "]}))
        assert load(path) == Progress(done=["a"], not_reached=["b"])

    def test_should_read_a_missing_file_as_none(self, tmp_path: Path) -> None:
        assert load(tmp_path / "progress.json") is None
        assert load(None) is None

    @pytest.mark.parametrize("text", ["{", "[]"])
    def test_should_read_a_bad_file_as_none(self, tmp_path: Path, text: str) -> None:
        path = tmp_path / "progress.json"
        path.write_text(text)
        assert load(path) is None

    def test_should_drop_entries_that_are_not_strings(self, tmp_path: Path) -> None:
        path = tmp_path / "progress.json"
        path.write_text('{"done": "a", "not_reached": [1, null, "b"], "run": 7}')
        assert load(path) == Progress(not_reached=["b"])

    def test_should_read_the_run(self, tmp_path: Path) -> None:
        path = tmp_path / "progress.json"
        path.write_text('{"run": "7", "run_done": ["a"]}')
        assert load(path) == Progress(run="7", run_done=["a"])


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


class TestLatestRun:
    """Tests for picking the run of the newest usable artifact."""

    @staticmethod
    def artifact(run: int, branch: str = "main", expired: bool = False) -> Any:
        return {"expired": expired, "workflow_run": {"id": run, "head_branch": branch}}

    def test_should_pick_the_first_unexpired_artifact_from_main(self) -> None:
        artifacts = [
            self.artifact(3, expired=True),
            self.artifact(2, branch="fix"),
            self.artifact(1),
        ]
        assert latest_run(artifacts) == 1

    def test_should_return_none_with_no_usable_artifact(self) -> None:
        assert latest_run([]) is None
        assert latest_run([{"expired": False}]) is None


class TestMerge:
    """Tests for the progress saved after a run."""

    def test_should_add_the_run_to_the_done_entries(self, repo: Path) -> None:
        previous = Progress(done=["core/main.go", "core/pkg"], not_reached=["x/go"])
        current = Progress(done=["x/go"], not_reached=["core/pkg"])
        assert merge(previous, current, repo) == Progress(
            done=["core/main.go", "x/go"], not_reached=["core/pkg"], run_done=["x/go"]
        )

    def test_should_drop_done_entries_that_no_longer_exist(self, repo: Path) -> None:
        current = Progress(done=["gone", "x/go"])
        merged = merge(Progress(done=["old"]), current, repo)
        assert merged is not None
        assert merged.done == ["x/go"]

    def test_should_keep_the_earlier_progress_with_no_file(self, repo: Path) -> None:
        previous = Progress(done=["x/go"], not_reached=["core"])
        assert merge(previous, None, repo) == previous
        assert merge(None, None, repo) is None

    def test_should_gather_what_the_attempts_of_a_run_finished(
        self, repo: Path
    ) -> None:
        first = merge(None, Progress(done=["core"]), repo, run="7")
        assert first is not None
        second = merge(first, Progress(done=["x/go"]), repo, run="7")
        assert second is not None
        assert second.run_done == ["core", "x/go"]
        third = merge(second, Progress(done=["core/pkg"]), repo, run="8")
        assert third == Progress(
            done=["core", "x/go", "core/pkg"], run="8", run_done=["core/pkg"]
        )

    def test_should_start_from_the_run_on_a_first_run(self, repo: Path) -> None:
        current = Progress(done=["x/go"], not_reached=["core"])
        assert merge(None, current, repo, run="7") == Progress(
            done=["x/go"], not_reached=["core"], run="7", run_done=["x/go"]
        )


class TestStart:
    """Tests for the entries a run starts with."""

    def test_should_list_the_existing_entries_not_reached(self, repo: Path) -> None:
        progress = Progress(
            done=["core/main.go"],
            not_reached=["core/pkg", "deleted/a.go", "x/go/x.go", "core/pkg"],
        )
        assert start(progress, repo) == ["core/pkg", "x/go/x.go"]

    def test_should_start_from_nothing_on_a_first_run(self, repo: Path) -> None:
        assert start(None, repo) == []

    def test_should_keep_the_unit_order_on_a_first_run(self, repo: Path) -> None:
        assert start(None, repo, ["b", "a", "c"]) == ["b", "a", "c"]

    def test_should_rotate_the_units(self, repo: Path) -> None:
        """Should put the units not reached first, the new ones next, and the done
        ones last, oldest first."""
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

    def test_should_map_entries_to_their_units(self, repo: Path) -> None:
        """Should read a trailing slash or star, a file in a unit, and a file
        directly in a directory unit."""
        units = ["core/pkg", "core/*", "x/go", "y"]
        progress = Progress(done=["core/pkg/a.go", "x/go/", "core/main.go", "y/*"])
        assert start(progress, repo, units) == ["core/pkg", "x/go", "core/*", "y"]

    def test_should_not_count_a_subdirectory_for_its_parent(self, repo: Path) -> None:
        progress = Progress(done=["core/pkg", "x/go/x.go"])
        assert start(progress, repo, ["core", "x"]) == ["core", "x"]
        assert start(progress, repo, ["core", "x"], flat=True) == ["core", "x"]

    def test_should_count_a_nested_file_only_for_deep_units(self, repo: Path) -> None:
        progress = Progress(done=["core/pkg/a.go"])
        assert start(progress, repo, ["core", "x"]) == ["x", "core"]
        assert start(progress, repo, ["core", "x"], flat=True) == ["core", "x"]

    def test_should_match_units_by_the_text_before_a_tab(self, repo: Path) -> None:
        progress = Progress(done=["a"], not_reached=["b"])
        assert start(progress, repo, ["a\t10", "b\t20"]) == ["b\t20", "a\t10"]


class TestPackages:
    """Tests for the packages a week of changes touched."""

    def test_should_rank_directories_by_added_lines(self) -> None:
        numstat = "\n".join(
            [
                "3\t9\tcore/pkg/a.go",
                "4\t0\tcore/pkg/b.go",
                "10\t1\tx/ts/src/c.ts",
                "2\t0\tcore/pkg/sub/d.go",
            ]
        )
        assert packages(numstat) == ["x/ts/src", "core/pkg", "core/pkg/sub"]

    def test_should_skip_generated_and_other_files(self) -> None:
        numstat = "\n".join(
            [
                "9\t0\tcore/pkg/types.gen.go",
                "9\t0\tclient/py/synnax/x_gen.py",
                "9\t0\tschemas/versions/v1/a.ts",
                "9\t0\tsite/docs/a.md",
                "-\t-\tconsole/icon.png",
                "9\t0\tsetup.py",
                "0\t9\tcore/gone/a.go",
                "bad line",
            ]
        )
        assert packages(numstat) == []


class TestSlices:
    """Tests for splitting an area into units of at most a number of lines."""

    def test_should_keep_a_small_directory_whole(self) -> None:
        lines = {"core/a/x.go": 10, "core/a/y.go": 20, "core/b/z.go": 5}
        assert slices(lines, 100) == [("core", 35)]

    def test_should_split_a_directory_over_the_limit(self) -> None:
        lines = {"core/m.go": 5, "core/a/x.go": 60, "core/b/y.go": 50}
        assert slices(lines, 100) == [("core/*", 5), ("core/a", 60), ("core/b", 50)]

    def test_should_split_the_files_of_a_directory_over_the_limit(self) -> None:
        lines = {"ni/b.h": 90, "ni/a.cpp": 30, "ni/sub/c.go": 10}
        assert slices(lines, 100) == [("ni/a.cpp", 30), ("ni/b.h", 90), ("ni/sub", 10)]

    def test_should_return_no_units_for_no_files(self) -> None:
        assert slices({}, 100) == []

    def test_should_not_name_a_directory_that_holds_other_files(self) -> None:
        lines = {"arc/ts/a.ts": 10, "arc/ts/b/c.ts": 5, "arc/m.go": 1}
        tracked = [*lines, "arc/go/x.go", "arc/ts/d.go"]
        del lines["arc/m.go"]
        assert slices(lines, 100, tracked) == [("arc/ts/a.ts", 10), ("arc/ts/b", 5)]


class TestPack:
    """Tests for packing units into slices of at most a number of lines."""

    def test_should_fill_each_slice_up_to_the_limit(self) -> None:
        units = [("a", 40), ("b", 40), ("c", 40), ("d", 10)]
        assert pack(units, 100) == [[("a", 40), ("b", 40)], [("c", 40), ("d", 10)]]

    def test_should_give_a_unit_over_the_limit_its_own_slice(self) -> None:
        units = [("a", 10), ("b", 500), ("c", 10)]
        assert pack(units, 100) == [[("a", 10)], [("b", 500)], [("c", 10)]]

    def test_should_return_no_slices_for_no_units(self) -> None:
        assert pack([], 100) == []


def _slice(id: str, day: int, units: list[str]) -> dict[str, Any]:
    area = id.rsplit("-", 1)[0]
    return {
        "id": id,
        "area": area,
        "day": day,
        "units": units,
        "lines": [1] * len(units),
    }


class TestWeek:
    """Tests for giving each unit of the areas a day of the week."""

    def test_should_pack_the_units_of_each_area_and_weekday(self) -> None:
        areas = {"a": [(f"a/{i}", 60) for i in range(20)], "b": [("b", 10)]}
        got = week(areas, 100)
        for s in got:
            assert all(weekday(s["area"], u) == s["day"] for u in s["units"])
            assert sum(s["lines"]) <= 100
            assert s["id"].startswith(f"{s['area']}-{s['day']}-")
        units = sorted(u for s in got for u in s["units"])
        assert units == sorted([*(f"a/{i}" for i in range(20)), "b"])

    def test_should_keep_the_day_of_a_unit_when_other_units_change(self) -> None:
        before = {s["units"][0]: s["day"] for s in week({"a": [("a/x", 1)]}, 1)}
        after = week({"a": [("a/w", 900), ("a/x", 1), ("a/y", 5)]}, 1)
        assert {u: s["day"] for s in after for u in s["units"]}["a/x"] == before["a/x"]

    def test_should_give_a_unit_the_same_day_each_time(self) -> None:
        assert weekday("go-core", "core/pkg") == weekday("go-core", "core/pkg")
        assert {weekday("a", f"u{i}") for i in range(100)} == set(range(7))


class TestUnfinished:
    """Tests for the slices of the last run that its attempts did not finish."""

    def test_should_keep_the_units_the_run_did_not_finish(self) -> None:
        previous = {"run": "7", "slices": [_slice("a-1", 0, ["x", "y", "z"])]}
        progress = {"a-1": Progress(done=["x"], run="7", run_done=["x", "z"])}
        assert unfinished(previous, progress) == [_slice("a-1", 0, ["y"])]

    def test_should_drop_a_finished_slice(self) -> None:
        previous = {"run": "7", "slices": [_slice("a-1", 0, ["x"])]}
        progress = {"a-1": Progress(run="7", run_done=["x"])}
        assert unfinished(previous, progress) == []

    def test_should_keep_every_unit_with_no_progress_of_the_run(self) -> None:
        """Progress of an older run is what a session that wrote nothing leaves."""
        s = _slice("a-1", 0, ["x", "y"])
        previous = {"run": "7", "slices": [s, _slice("b-1", 1, ["z"])]}
        progress = {"a-1": Progress(run="6", run_done=["x", "y"]), "b-1": None}
        assert unfinished(previous, progress) == [s, _slice("b-1", 1, ["z"])]

    def test_should_carry_nothing_with_no_last_plan(self) -> None:
        assert unfinished(None, {}) == []


AGENT = "Run the agent"


def _job(
    name: str, conclusion: str | None, *steps: tuple[str, str | None]
) -> dict[str, Any]:
    return {
        "name": name,
        "conclusion": conclusion,
        "steps": [
            {
                "name": n,
                "number": i + 1,
                "status": "in_progress" if c is None else "completed",
                "conclusion": c,
            }
            for i, (n, c) in enumerate(steps)
        ],
    }


def _pr(number: int, title: str, *labels: str) -> dict[str, Any]:
    return {
        "number": number,
        "title": title,
        "url": f"https://pr/{number}",
        "labels": [{"name": n} for n in labels],
    }


class TestFailedJobs:
    """Tests for the failed jobs of a run and where each failed."""

    def test_should_name_a_post_step_that_failed_after_the_agent(self) -> None:
        job = _job(
            "Agent (go-arc-0-1) / Run (claude)",
            "failure",
            ("Mint the GitHub App token", "success"),
            ("Run the agent", "success"),
            ("Upload the progress", "success"),
            ("Post Mint the GitHub App token", None),
        )
        assert failed_jobs([job]) == {
            "after the agent step": ["go-arc-0-1 (Post Mint the GitHub App token)"]
        }

    def test_should_tell_the_agent_step_from_a_step_before_it(self) -> None:
        agent = _job(
            "Agent (a-1) / Run (claude)", "failure", ("Run the agent", "failure")
        )
        setup = _job(
            "Agent (b-1) / Run (claude)",
            "failure",
            ("Install the agent CLIs", "failure"),
            ("Run the agent", "skipped"),
        )
        assert failed_jobs([agent, setup]) == {
            "in the agent step": ["a-1 (Run the agent)"],
            "before the agent step": ["b-1 (Install the agent CLIs)"],
        }

    def test_should_skip_passed_and_running_jobs(self) -> None:
        jobs = [
            _job("Agent (a-1) / Run (claude)", "success", ("Run the agent", "success")),
            _job("Post to Slack", None, ("Post the PRs the run opened", None)),
        ]
        assert failed_jobs(jobs) == {}

    def test_should_name_a_job_with_no_agent_step_by_its_name(self) -> None:
        job = _job("Plan the slices", "failure", ("Plan the slices", "failure"))
        assert failed_jobs([job]) == {"": ["Plan the slices (Plan the slices)"]}

    def test_should_group_a_stopped_job_by_its_cause(self) -> None:
        limit, login = STOPS
        jobs = [
            _job(f"Agent ({n}) / Run (claude)", "failure", (AGENT, "failure"), *after)
            for n, after in (
                ("a-1", [(limit, "success")]),
                ("b-1", [(login, "success")]),
            )
        ]
        assert failed_jobs(jobs) == {
            "at a usage limit": ["a-1"],
            "when Claude rejected the login": ["b-1"],
        }

    def test_should_name_the_conclusion_of_a_job_with_no_steps(self) -> None:
        job = {"name": "Agent (a-1) / Run (claude)", "conclusion": "cancelled"}
        assert failed_jobs([job]) == {"": ["a-1 (cancelled)"]}


class TestSummary:
    """Tests for the Slack text of a bug hunt run."""

    SAVED: ClassVar[dict[str, Any]] = {
        "run": "7",
        "slices": [_slice("a-1", 0, ["x", "y"]), _slice("b-1", 1, ["z"])],
        "left": [],
    }
    DONE: ClassVar[dict[str, Progress | None]] = {
        "a-1": Progress(run="7", run_done=["x", "y"]),
        "b-1": Progress(run="7", run_done=["z"]),
    }

    def head(self, text: str) -> str:
        return text.split("\n")[0]

    def test_should_say_every_slice_finished(self) -> None:
        text = summary(self.SAVED, self.DONE, [], [], "https://run")
        assert self.head(text) == (
            "*Bug hunt*: 0 PRs opened. Every slice finished. <https://run|Run>"
        )

    def test_should_not_say_slices_did_not_finish_for_a_failed_post_step(
        self,
    ) -> None:
        job = _job(
            "Agent (a-1) / Run (claude)",
            "failure",
            ("Run the agent", "success"),
            ("Post Mint the GitHub App token", None),
        )
        text = summary(self.SAVED, self.DONE, [], [job], "https://run")
        assert self.head(text) == (
            "*Bug hunt*: 0 PRs opened. 1 job failed after the agent step: a-1 "
            "(Post Mint the GitHub App token). <https://run|Run>"
        )

    def test_should_name_the_usage_limit_and_how_to_run_again(self) -> None:
        limit = (next(iter(STOPS)), "success")
        jobs = [
            _job("Agent (a-1) / Run (claude)", "failure", (AGENT, "failure"), limit),
            _job("Agent (b-1) / Run (claude)", "failure", (AGENT, "failure"), limit),
            _job("Agent (c-1) / Run (claude)", "failure", (AGENT, "failure")),
        ]
        text = summary(self.SAVED, self.DONE, [], jobs, "https://run")
        assert self.head(text) == (
            "*Bug hunt*: 0 PRs opened. 1 job failed in the agent step: c-1 (Run the "
            "agent). 2 jobs stopped at a usage limit: a-1, b-1. To run the work again, "
            "rerun the failed jobs of the run. <https://run|Run>"
        )

    def test_should_name_the_slices_that_left_units(self) -> None:
        progress = {"a-1": Progress(run="7", run_done=["x"]), "b-1": None}
        text = summary(self.SAVED, progress, [], [], "https://run")
        assert "2 slices left 2 units for the next run: a-1, b-1." in self.head(text)

    def test_should_count_the_slices_over_the_limit(self) -> None:
        saved = {**self.SAVED, "left": [_slice("c-1", 2, ["w"])]}
        text = summary(saved, self.DONE, [], [], "https://run")
        assert "1 more slice waits for the next run." in self.head(text)

    def test_should_say_the_plan_could_not_be_read(self) -> None:
        text = summary(None, {}, [], [], "https://run")
        assert "The plan and progress of the run could not be read." in self.head(text)
        assert "Every slice finished." not in text

    def test_should_list_one_line_per_pr_by_tier(self) -> None:
        prs = [
            _pr(1, "Fix <a> & b", "review/human"),
            _pr(2, "Fix c", "review/bot"),
            _pr(3, "Fix d"),
        ]
        text = summary(self.SAVED, self.DONE, prs, [], "https://run")
        assert text.split("\n")[1:] == [
            "Label - Classify can still raise a tier and request a review.",
            "",
            "*Needs your review*",
            "• <https://pr/1|#1> Fix &lt;a&gt; &amp; b",
            "",
            "*No tier label*",
            "• <https://pr/3|#3> Fix d",
            "",
            "1 review/bot PR merges on its own.",
        ]

    def test_should_count_the_review_bot_prs_on_one_line(self) -> None:
        prs = [_pr(n, f"Fix {n}", "review/bot") for n in range(1, 25)]
        text = summary(self.SAVED, self.DONE, prs, [], "https://run")
        assert text.split("\n")[-1] == "24 review/bot PRs merge on their own."
        assert "• " not in text

    def human(self, number: int, state: str = "OPEN", *labels: str) -> dict[str, Any]:
        tier = labels or ("review/human",)
        return {**_pr(number, f"Fix {number}", *tier), "state": state}

    def test_should_link_the_human_prs_an_earlier_post_listed(self) -> None:
        """Should list the PRs no earlier post listed, and link the open ones it did
        on one line."""
        prs = [
            self.human(1),
            self.human(2),
            self.human(3, "MERGED"),
            self.human(4),
        ]
        text = summary(self.SAVED, self.DONE, prs, [], "https://run", {1, 2, 3})
        assert text.split("\n")[2:] == [
            "",
            "*Needs your review*",
            "• <https://pr/4|#4> Fix 4",
            "2 more from an earlier post still wait: <https://pr/1|#1>, "
            "<https://pr/2|#2>",
        ]

    def test_should_list_a_pr_raised_to_review_human_after_a_post(self) -> None:
        """Should list a PR by name when the earlier post did not list it as
        review/human, however old the PR is."""
        prs = [self.human(1), self.human(2)]
        text = summary(self.SAVED, self.DONE, prs, [], "https://run", {2})
        assert text.split("\n")[2:] == [
            "",
            "*Needs your review*",
            "• <https://pr/1|#1> Fix 1",
            "1 more from an earlier post still waits: <https://pr/2|#2>",
        ]

    def test_should_drop_the_section_when_no_earlier_pr_waits(self) -> None:
        prs = [self.human(1, "MERGED")]
        text = summary(self.SAVED, self.DONE, prs, [], "https://run", {1})
        assert "*Needs your review*" not in text

    def test_should_still_list_the_prs_with_no_tier(self) -> None:
        prs = [self.human(1, "OPEN", "cpp-client")]
        text = summary(self.SAVED, self.DONE, prs, [], "https://run", {1})
        assert text.split("\n")[2:] == [
            "",
            "*No tier label*",
            "• <https://pr/1|#1> Fix 1",
        ]

    def test_should_list_every_pr_with_no_earlier_post(self) -> None:
        text = summary(self.SAVED, self.DONE, [self.human(1)], [], "https://run")
        assert text.split("\n")[-1] == "• <https://pr/1|#1> Fix 1"


class TestReadPosted:
    """Tests for reading the PRs that earlier posts of a run listed."""

    def test_should_join_the_lists_of_every_post(self, tmp_path: Path) -> None:
        (tmp_path / "posted-prs-1").mkdir()
        (tmp_path / "posted-prs-1/posted.json").write_text("[1, 2]")
        (tmp_path / "posted-prs-2").mkdir()
        (tmp_path / "posted-prs-2/posted.json").write_text("[3]")
        assert read_posted(tmp_path) == {1, 2, 3}

    def test_should_skip_bad_files(self, tmp_path: Path) -> None:
        (tmp_path / "a.json").write_text("{")
        (tmp_path / "b.json").write_text('{"n": 1}')
        (tmp_path / "c.json").write_text('[1, "2"]')
        assert read_posted(tmp_path) == {1}

    def test_should_read_none_with_no_directory(self, tmp_path: Path) -> None:
        assert read_posted(None) == set()
        assert read_posted(tmp_path / "missing") == set()


class TestStepSummary:
    """Tests for the step summary of a bug hunt run."""

    def test_should_list_every_pr_with_its_tier(self) -> None:
        prs = [_pr(1, "Fix a", "review/bot"), _pr(2, "Fix b", "core")]
        assert step_summary(prs).split("\n") == [
            "# Bug hunt",
            "",
            "- [#1](https://pr/1) Fix a (review/bot)",
            "- [#2](https://pr/2) Fix b (no tier)",
            "",
        ]

    def test_should_say_when_no_pr_opened(self) -> None:
        assert "No PRs opened." in step_summary([])


class TestPlan:
    """Tests for the slices that run, and the slices left for the next run."""

    def test_should_run_the_waiting_slices_first_then_the_days(self) -> None:
        slices_of_week = [_slice("a-1", 0, ["x"]), _slice("a-2", 1, ["y"])]
        waiting = [_slice("b-1", 4, ["z"])]
        assert plan(slices_of_week, [1], waiting, 70) == (
            [_slice("b-1", 4, ["z"]), _slice("a-2", 1, ["y"])],
            [],
        )

    def test_should_run_a_slice_of_the_day_whole_when_it_waited(self) -> None:
        slices_of_week = [_slice("a-1", 0, ["x", "y"])]
        waiting = [_slice("a-1", 0, ["y"])]
        assert plan(slices_of_week, [0], waiting, 70) == (slices_of_week, [])

    def test_should_run_the_slices_of_each_weekday_in_order(self) -> None:
        slices_of_week = [_slice(f"a-{i}", i, ["x"]) for i in range(7)]
        ran, _ = plan(slices_of_week, [6, 0], [], 70)
        assert ran == [slices_of_week[6], slices_of_week[0]]

    def test_should_leave_the_slices_over_the_limit_for_the_next_run(self) -> None:
        slices_of_week = [_slice(f"a-{i}", i % 2, ["x"]) for i in range(6)]
        waiting = [_slice("b-1", 3, ["z"])]
        ran, left = plan(slices_of_week, [0, 1], waiting, 4)
        assert [s["id"] for s in ran] == ["b-1", "a-0", "a-2", "a-4"]
        assert [s["id"] for s in left] == ["a-1", "a-3", "a-5"]

    def test_should_fail_with_a_limit_above_the_matrix_limit(self) -> None:
        with pytest.raises(ValueError, match="257 slices"):
            plan([], [0], [], 257)


class TestDays:
    """Tests for the weekdays a run plans."""

    def test_should_plan_the_weekday_of_the_date(self) -> None:
        # 2026-12-04 is a Friday.
        assert days(date(2026, 12, 4), None) == [5]
        assert days(date(2026, 12, 6), date(2026, 12, 5)) == [0]

    def test_should_plan_the_days_no_run_planned_oldest_first(self) -> None:
        assert days(date(2026, 12, 4), date(2026, 12, 1)) == [3, 4, 5]

    def test_should_plan_at_most_a_week(self) -> None:
        assert days(date(2026, 12, 4), date(2026, 11, 1)) == [6, 0, 1, 2, 3, 4, 5]

    def test_should_plan_the_date_again_on_the_same_day(self) -> None:
        assert days(date(2026, 12, 4), date(2026, 12, 4)) == [5]


class TestMain:
    """Tests for the command line."""

    def test_should_print_one_entry_per_line(self, repo: Path, tmp_path: Path) -> None:
        previous = tmp_path / "progress.json"
        previous.write_text(json.dumps({"done": ["a"], "not_reached": ["b"]}))
        units = tmp_path / "units.txt"
        units.write_text("a\n\nb\nc\n")
        out = run("start", "--previous", previous, "--units", units, cwd=repo)
        assert out == "b\nc\na\n"

    def test_should_print_the_packages(self, tmp_path: Path) -> None:
        out = subprocess.run(
            [sys.executable, SCRIPT, "packages"],
            input="1\t0\tcore/a.go\n",
            check=True,
            capture_output=True,
            text=True,
            cwd=tmp_path,
        ).stdout
        assert out == "core\n"

    def test_should_plan_the_tracked_source_files(self, repo: Path) -> None:
        """Should skip test files, generated files, other files, untracked files, and
        excluded paths, and keep the files of a tests directory."""
        (repo / "core/pkg/a_test.go").write_text("package x\n" * 50)
        (repo / "core/pkg/notes.md").write_text("text\n" * 50)
        (repo / "core/pkg/gen.go").write_text("// Code generated. DO NOT EDIT.\n" * 9)
        (repo / "core/untracked.go").write_text("package x\n" * 50)
        (repo / "core/tests").mkdir()
        (repo / "core/tests/case.py").write_text("x = 1\n")
        (repo / "areas.json").write_text(
            json.dumps({"core": ["core", ":(exclude)core/main.go"], "x": ["x"]})
        )
        subprocess.run(["git", "init", "-q"], check=True, cwd=repo)
        tracked = ["core/pkg", "core/main.go", "core/tests", "x"]
        subprocess.run(["git", "add", *tracked], check=True, cwd=repo)
        # With the last plan a week before, the run plans every weekday.
        last = repo / "last/bug-hunt-plan"
        last.mkdir(parents=True)
        (last / "plan.json").write_text(json.dumps({"date": "2026-11-29"}))
        out = repo / "plan/plan.json"
        args = ["plan", "--areas", "areas.json", "--date", "2026-12-06"]
        args += ["--previous", "last", "--max-lines", "3", "--out", str(out)]
        printed = json.loads(run(*args, "--run", "7", cwd=repo))
        units = sorted(u for s in printed if s["area"] == "core" for u in s["units"])
        assert units == ["core/pkg", "core/tests"]
        saved = json.loads(out.read_text())
        assert saved == {
            "run": "7",
            "date": "2026-12-06",
            "slices": printed,
            "left": [],
        }

    def test_should_plan_the_left_then_unfinished_slices_of_the_last_run(
        self, repo: Path
    ) -> None:
        (repo / "areas.json").write_text(json.dumps({"x": ["x"]}))
        subprocess.run(["git", "init", "-q"], check=True, cwd=repo)
        subprocess.run(["git", "add", "x"], check=True, cwd=repo)
        last = repo / "last"
        (last / "bug-hunt-plan").mkdir(parents=True)
        old = {"id": "y-2", "area": "y", "day": 3, "units": ["y/a", "y/b"]}
        left = {"id": "z-4-1", "area": "z", "day": 4, "units": ["z"], "lines": [5]}
        (last / "bug-hunt-plan/plan.json").write_text(
            json.dumps(
                {
                    "run": "7",
                    "date": "2026-12-07",
                    "slices": [{**old, "lines": [1, 2]}],
                    "left": [left],
                }
            )
        )
        (last / "progress-bug-hunt-y-2").mkdir()
        (last / "progress-bug-hunt-y-2/progress.json").write_text(
            json.dumps({"run": "7", "run_done": ["y/a"]})
        )
        args: list[str | Path] = ["plan", "--areas", "areas.json"]
        args += ["--date", "2026-12-07"]
        args += ["--previous", last, "--limit", "2"]
        assert json.loads(run(*args, cwd=repo)) == [
            left,
            {**old, "units": ["y/b"], "lines": [2]},
        ]

    def test_should_fail_with_no_matrix_above_the_matrix_limit(
        self, repo: Path
    ) -> None:
        (repo / "areas.json").write_text(json.dumps({"x": ["x"]}))
        subprocess.run(["git", "init", "-q"], check=True, cwd=repo)
        subprocess.run(["git", "add", "x"], check=True, cwd=repo)
        args = ["plan", "--areas", "areas.json", "--date", "2026-12-06"]
        result = subprocess.run(
            [sys.executable, SCRIPT, *args, "--limit", "257"],
            capture_output=True,
            text=True,
            cwd=repo,
        )
        assert result.returncode == 1
        assert "257 slices are more than 256 matrix jobs" in result.stderr
        assert result.stdout == ""

    def test_should_run_with_no_previous_file(self, repo: Path) -> None:
        assert run("start", "--previous", "missing.json", cwd=repo) == ""

    def test_should_print_the_merged_progress(self, repo: Path, tmp_path: Path) -> None:
        current = tmp_path / "current.json"
        current.write_text(json.dumps({"done": ["x/go"], "not_reached": ["core"]}))
        out = tmp_path / "save/progress.json"
        args = ["merge", "--previous", "missing.json", "--current", str(current)]
        run(*args, "--out", out, cwd=repo)
        assert json.loads(out.read_text()) == {
            "done": ["x/go"],
            "not_reached": ["core"],
            "run": "",
            "run_done": ["x/go"],
        }

    def test_should_write_nothing_with_no_progress(self, tmp_path: Path) -> None:
        args = [
            "merge",
            "--previous",
            "a.json",
            "--current",
            "b.json",
            "--out",
            "c.json",
        ]
        run(*args, cwd=tmp_path)
        assert not (tmp_path / "c.json").exists()

    def test_should_print_the_summary_of_the_run(self, tmp_path: Path) -> None:
        (tmp_path / "run/bug-hunt-plan").mkdir(parents=True)
        (tmp_path / "run/bug-hunt-plan/plan.json").write_text(
            json.dumps({"run": "7", "slices": [_slice("a-1", 0, ["x"])], "left": []})
        )
        (tmp_path / "prs.json").write_text(json.dumps([_pr(1, "Fix a")]))
        (tmp_path / "jobs.json").write_text("[]")
        args = ["summary", "--dir", "run", "--prs", "prs.json", "--jobs", "jobs.json"]
        out = run(*args, "--run-url", "https://run", cwd=tmp_path)
        assert out.startswith(
            "*Bug hunt*: 1 PR opened. 1 slice left 1 unit for the next run: a-1. "
        )

    def test_should_record_the_human_prs_the_post_listed(self, tmp_path: Path) -> None:
        """Should record only the review/human PRs that no earlier post listed."""
        (tmp_path / "posted/posted-prs-1").mkdir(parents=True)
        (tmp_path / "posted/posted-prs-1/posted.json").write_text("[1]")
        prs = [_pr(1, "a", "review/human"), _pr(2, "b", "review/human"), _pr(3, "c")]
        (tmp_path / "prs.json").write_text(json.dumps(prs))
        (tmp_path / "jobs.json").write_text("[]")
        args = ["summary", "--dir", "run", "--prs", "prs.json", "--jobs", "jobs.json"]
        posted = ["--posted", "posted", "--record", "out.json"]
        run(*args, "--run-url", "https://run", *posted, cwd=tmp_path)
        assert json.loads((tmp_path / "out.json").read_text()) == [2]


class TestFetch:
    """Tests for downloading the newest progress artifact."""

    GH = """#!/usr/bin/env bash
echo "$*" >> "$LOG"
if [ "$1" = api ]; then
    [ -n "$API_FAIL" ] && exit 1
    echo '{"artifacts": [{"expired": false,
        "workflow_run": {"id": 7, "head_branch": "main"}}]}'
    exit 0
fi
dir="${@: -1}"
mkdir -p "$dir"
echo '{"done": ["x"]}' > "$dir/progress.json"
"""

    @pytest.fixture
    def gh(self, tmp_path: Path) -> dict[str, str]:
        bin_dir = tmp_path / "bin"
        bin_dir.mkdir()
        (bin_dir / "gh").write_text(self.GH)
        (bin_dir / "gh").chmod(0o755)
        return {
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "LOG": str(tmp_path / "log"),
        }

    def test_should_download_the_newest_artifact(
        self, tmp_path: Path, gh: dict[str, str]
    ) -> None:
        run("fetch", "progress-x", "out", "--repo", "o/r", cwd=tmp_path, **gh)
        assert (tmp_path / "out/progress.json").is_file()
        log = (tmp_path / "log").read_text().splitlines()
        assert log == [
            "api repos/o/r/actions/artifacts?name=progress-x&per_page=20",
            "run download 7 --repo o/r -n progress-x --dir out",
        ]

    def test_should_fail_with_no_file_when_a_call_fails(
        self, tmp_path: Path, gh: dict[str, str]
    ) -> None:
        result = subprocess.run(
            [sys.executable, SCRIPT, "fetch", "progress-x", "out"],
            capture_output=True,
            cwd=tmp_path,
            env={**os.environ, **gh, "API_FAIL": "1"},
        )
        assert result.returncode == 1
        assert not (tmp_path / "out").exists()
