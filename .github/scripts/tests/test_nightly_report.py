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
from dataclasses import replace
from pathlib import Path
from typing import Any

import nightly_report
from nightly_report import PR, listed, parse_prs, slack_message, summary, theme_status

RUN = "https://github.com/o/r/actions/runs/7"
THEMES = ["flake-hunt", "slop", "duplication-go", "duplication-cpp"]
SCRIPT = Path(__file__).parent.parent / "nightly_report.py"


SINCE = "2026-12-04T07:00:00Z"


def raw(
    number: int,
    *,
    theme: str = "slop",
    labels: tuple[str, ...] = ("review/bot",),
    body: str | None = None,
    branch: str | None = None,
    created: str = "2026-12-04T07:30:00Z",
) -> dict[str, Any]:
    return {
        "number": number,
        "title": f"[core] Fix {number}",
        "url": f"https://github.com/o/r/pull/{number}",
        "labels": [{"name": name} for name in labels],
        "body": f"Text\n\nNightly run 7: {theme}" if body is None else body,
        "headRefName": branch or f"agent/nightly-{theme}-fix",
        "createdAt": created,
    }


def pr(number: int, *, theme: str = "slop", tier: str = "review/bot") -> PR:
    url = f"https://github.com/o/r/pull/{number}"
    return PR(
        number=number, title=f"[core] Fix {number}", url=url, tier=tier, theme=theme
    )


class TestParsePRs:
    """Tests for picking the PRs of the run and reading their theme and tier."""

    def test_should_read_the_theme_from_the_body(self) -> None:
        """Should take the theme from the run line, not the branch."""
        prs = parse_prs(
            [raw(1, theme="duplication-go", branch="agent/nightly-duplication-x")],
            "7",
            THEMES,
            SINCE,
        )
        assert prs[0].theme == "duplication-go"

    def test_should_keep_a_pr_with_the_run_line_from_any_branch(self) -> None:
        """Should keep a PR with the run line even with no since time."""
        prs = parse_prs([raw(1, branch="fix", created="2020-01-01")], "7", THEMES, "")
        assert [p.number for p in prs] == [1]

    def test_should_fall_back_to_the_longest_theme_in_the_branch(self) -> None:
        """Should match the longest theme that prefixes the branch slug."""
        prs = parse_prs(
            [raw(1, body="", branch="agent/nightly-duplication-cpp-mock")],
            "7",
            ["duplication", *THEMES],
            SINCE,
        )
        assert prs[0].theme == "duplication-cpp"

    def test_should_name_an_unknown_theme_from_the_branch(self) -> None:
        prs = parse_prs([raw(1, body="", branch="agent/nightly-x")], "7", THEMES, SINCE)
        assert prs[0].theme == "unknown theme"

    def test_should_read_a_null_body(self) -> None:
        """Should treat a null body as empty and fall back to the branch."""
        prs = parse_prs([raw(1) | {"body": None}], "7", THEMES, SINCE)
        assert prs[0].theme == "slop"

    def test_should_read_the_state(self) -> None:
        merged = {**raw(1), "state": "MERGED"}
        prs = parse_prs([merged, raw(2)], "7", THEMES, SINCE)
        assert [p.open for p in prs] == [False, True]

    def test_should_drop_prs_that_are_not_of_the_run(self) -> None:
        """Should drop the PRs of another run, another branch, or an earlier time,
        and every PR with no run line when no since time is given."""
        prs = parse_prs(
            [
                raw(1, body="Nightly run 8: slop"),
                raw(2, body="", branch="fix-slop"),
                raw(3, body="", created="2026-12-04T06:59:59Z"),
            ],
            "7",
            THEMES,
            SINCE,
        )
        assert prs == []
        assert parse_prs([raw(4, body="")], "7", THEMES, "") == []

    def test_should_read_the_tier(self) -> None:
        """Should take the review label as the tier, and no label as no tier."""
        prs = parse_prs(
            [raw(1, labels=("core", "review/human")), raw(2, labels=("core",))],
            "7",
            THEMES,
            SINCE,
        )
        assert [p.tier for p in prs] == ["review/human", ""]

    def test_should_sort_by_theme_and_number(self) -> None:
        """Should order the PRs as the themes run, then by number."""
        prs = parse_prs(
            [raw(3, theme="slop"), raw(2, theme="flake-hunt"), raw(1, theme="slop")],
            "7",
            THEMES,
            SINCE,
        )
        assert [p.number for p in prs] == [2, 1, 3]


class TestThemeStatus:
    """Tests for the line of a theme."""

    def test_should_say_when_a_theme_did_not_run(self) -> None:
        assert theme_status("slop", None, 0) == "slop: did not run"

    def test_should_say_when_a_theme_did_not_finish(self) -> None:
        assert theme_status("slop", "failure", 2) == "slop: did not finish (failure)"

    def test_should_say_when_a_theme_opened_no_pr(self) -> None:
        assert theme_status("slop", "success", 0) == "slop: no PR"

    def test_should_say_nothing_for_a_theme_that_opened_prs(self) -> None:
        assert theme_status("slop", "success", 1) is None


class TestSlackMessage:
    """Tests for the one Slack message of the run."""

    def test_should_group_prs_by_tier(self) -> None:
        """Should list the human tier first, then no tier, then count the bot tier."""
        prs = [
            pr(1, tier="review/bot"),
            pr(2, theme="flake-hunt", tier="review/human"),
            pr(3, tier=""),
            pr(4, tier="review/bot"),
        ]
        results = dict.fromkeys(THEMES, "success")
        assert slack_message(prs, THEMES, results, RUN, "success").split("\n") == [
            f"*Nightly agents*: 4 PRs opened. <{RUN}|Run>",
            "",
            "*Needs your review*",
            "• <https://github.com/o/r/pull/2|#2> [core] Fix 2 — flake-hunt",
            "",
            "*No tier label*",
            "• <https://github.com/o/r/pull/3|#3> [core] Fix 3 — slop",
            "",
            "2 review/bot PRs merge on their own.",
            "",
            "duplication-go: no PR",
            "duplication-cpp: no PR",
        ]

    def test_should_list_themes_with_no_pr_or_no_finish(self) -> None:
        """Should name a theme that failed, did not run, or opened no PR."""
        results = {"flake-hunt": "success", "slop": "failure", "duplication-go": "x"}
        text = slack_message([pr(1)], THEMES, results, RUN, "success")
        assert text.split("\n")[-4:] == [
            "flake-hunt: no PR",
            "slop: did not finish (failure)",
            "duplication-go: did not finish (x)",
            "duplication-cpp: did not run",
        ]

    def test_should_say_what_stopped_the_agent_jobs(self) -> None:
        stopped = "Stopped at a usage limit: Agent (slop) / Agent / Run (claude)."
        results = {"slop": "failure"}
        text = slack_message([], ["slop"], results, RUN, "success", stopped=stopped)
        assert text.split("\n")[-2:] == ["slop: did not finish (failure)", stopped]

    def test_should_say_when_no_pr_opened(self) -> None:
        text = slack_message([], ["slop"], {"slop": "success"}, RUN, "success")
        assert text == f"*Nightly agents*: 0 PRs opened. <{RUN}|Run>\n\nslop: no PR"

    def test_should_say_when_no_agent_ran(self) -> None:
        """Should not read like a quiet night when the theme list is empty."""
        text = slack_message([], [], {}, RUN, "failure")
        assert text == (
            f"*Nightly agents*: 0 PRs opened. <{RUN}|Run>\n\nNo agent ran (failure)."
        )

    def test_should_escape_titles(self) -> None:
        """Should escape the characters Slack reads as markup."""
        item = PR(number=1, title="a < b & c > d", url="u", tier="", theme="slop")
        text = slack_message([item], ["slop"], {"slop": "success"}, RUN, "success")
        assert "a &lt; b &amp; c &gt; d" in text

    def test_should_count_one_bot_pr_in_the_singular(self) -> None:
        text = slack_message([pr(1)], ["slop"], {"slop": "success"}, RUN, "success")
        assert "1 review/bot PR merges on its own." in text.split("\n")
        assert "#1>" not in text

    def test_should_drop_the_lowest_tier_prs_past_the_limit(self) -> None:
        """Should keep the message short, the human tier, and the theme lines."""
        prs = [pr(1, tier="review/human")] + [pr(n, tier="") for n in range(100, 200)]
        text = slack_message(prs, ["slop", "x"], {"slop": "success"}, RUN, "success")
        lines = text.split("\n")
        assert len(text) <= nightly_report.MAX_LENGTH + 100
        assert "#1>" in lines[3]
        assert lines[-1] == "x: did not run"
        assert lines[-3].startswith("…and ")
        assert lines[-3].endswith(" more PRs, listed in the run summary.")
        kept = sum(line.startswith("• ") for line in lines)
        assert lines[-3] == f"…and {101 - kept} more PRs, listed in the run summary."

    def test_should_put_the_dropped_count_above_the_bot_count(self) -> None:
        """Should not let the dropped PRs read as more review/bot PRs."""
        prs = [pr(n, tier="") for n in range(100, 200)] + [pr(1), pr(2)]
        text = slack_message(prs, ["slop"], {"slop": "success"}, RUN, "success")
        lines = text.split("\n")
        bot = lines.index("2 review/bot PRs merge on their own.")
        assert lines[bot - 2].startswith("…and ")
        assert lines[bot - 3].startswith("• ")

    def test_should_stop_when_no_pr_is_left_to_drop(self) -> None:
        """Should keep every theme line even past the limit."""
        themes = [f"theme-{n:04}" for n in range(400)]
        text = slack_message([], themes, {}, RUN, "success")
        assert text.endswith("theme-0399: did not run")

    def human(
        self, number: int, *, tier: str = "review/human", is_open: bool = True
    ) -> PR:
        return replace(pr(number, tier=tier), open=is_open)

    def message(self, prs: list[PR], posted: set[int] | None = None) -> list[str]:
        text = slack_message(prs, ["slop"], {"slop": "success"}, RUN, "success", posted)
        return text.split("\n")[1:]

    def test_should_link_the_human_prs_an_earlier_post_listed(self) -> None:
        """Should list the PRs no earlier post listed, and link the open ones it did
        on one line."""
        prs = [
            self.human(1),
            self.human(2),
            self.human(3, is_open=False),
            self.human(4),
            self.human(5, tier=""),
        ]
        assert self.message(prs, {1, 2, 3, 5}) == [
            "",
            "*Needs your review*",
            "• <https://github.com/o/r/pull/4|#4> [core] Fix 4 — slop",
            "2 more from an earlier post still wait: "
            "<https://github.com/o/r/pull/1|#1>, <https://github.com/o/r/pull/2|#2>",
            "",
            "*No tier label*",
            "• <https://github.com/o/r/pull/5|#5> [core] Fix 5 — slop",
        ]

    def test_should_list_a_pr_raised_to_review_human_after_a_post(self) -> None:
        """Should list a PR by name when the earlier post did not list it as
        review/human."""
        assert self.message([self.human(1), self.human(2)], {2}) == [
            "",
            "*Needs your review*",
            "• <https://github.com/o/r/pull/1|#1> [core] Fix 1 — slop",
            "1 more from an earlier post still waits: "
            "<https://github.com/o/r/pull/2|#2>",
        ]

    def test_should_list_every_pr_with_no_earlier_post(self) -> None:
        assert self.message([self.human(1)])[-1] == (
            "• <https://github.com/o/r/pull/1|#1> [core] Fix 1 — slop"
        )


class TestListed:
    """Tests for the review/human PRs that a message lists on their own lines."""

    def test_should_leave_out_a_line_the_length_limit_dropped(self) -> None:
        prs = [pr(1, tier="review/human"), pr(2, tier="review/human"), pr(3)]
        text = "• <https://github.com/o/r/pull/1|#1> [core] Fix 1 — slop"
        assert listed(prs, text) == [1]

    def test_should_leave_out_a_pr_on_the_waiting_line(self) -> None:
        prs = [pr(1, tier="review/human")]
        text = "1 more from an earlier post still waits: <https://github.com/o/r/pull/1|#1>"
        assert listed(prs, text) == []


class TestSummary:
    """Tests for the step summary."""

    def test_should_hold_the_prs_and_each_full_report(self) -> None:
        text = summary(
            [pr(1, tier="")],
            ["slop", "flake-hunt", "duplication-go"],
            {"slop": "success", "flake-hunt": "failure"},
            {"slop": "Opened #1.\n", "flake-hunt": "Partial."},
            "success",
        )
        assert text == (
            "# Nightly agents\n\n"
            "- [#1](https://github.com/o/r/pull/1) [core] Fix 1 (slop, no tier)\n\n"
            "## slop\n\nOpened #1.\n\n"
            "## flake-hunt\n\nThe agent did not finish (failure).\n\nPartial.\n\n"
            "## duplication-go\n\nDid not run.\n"
        )

    def test_should_say_when_no_pr_opened_or_no_report(self) -> None:
        text = summary([], ["slop"], {"slop": "success"}, {}, "success")
        assert text == "# Nightly agents\n\nNo PRs opened.\n\n## slop\n\nNo report.\n"

    def test_should_say_when_no_agent_ran(self) -> None:
        text = summary([], [], {}, {}, "failure")
        assert text == "# Nightly agents\n\nNo PRs opened.\n\nNo agent ran (failure).\n"


class TestMain:
    """Tests for the command line."""

    def test_should_print_the_payload_and_append_the_summary(
        self, tmp_path: Path
    ) -> None:
        prs = tmp_path / "prs.json"
        prs.write_text(json.dumps([raw(1)]))
        (tmp_path / "slop.md").write_text("Opened #1.\n")
        (tmp_path / "slop.result").write_text("success\n")
        out = tmp_path / "summary.md"
        out.write_text("before\n")
        result = subprocess.run(
            [
                sys.executable,
                str(SCRIPT),
                "--run-id=7",
                f"--run-url={RUN}",
                '--themes=["slop", "flake-hunt"]',
                f"--prs={prs}",
                f"--reports={tmp_path}",
                f"--summary={out}",
                "--prompt-result=success",
                "--since=2026-12-04T07:00:00Z",
            ],
            check=True,
            capture_output=True,
            text=True,
        )
        assert json.loads(result.stdout)["text"].split("\n")[-1] == (
            "flake-hunt: did not run"
        )
        assert out.read_text().startswith("before\n# Nightly agents\n")
        assert "## slop\n\nOpened #1." in out.read_text()

    def test_should_record_the_human_prs_the_post_listed(self, tmp_path: Path) -> None:
        """Should record only the review/human PRs that no earlier post listed."""
        (tmp_path / "posted/posted-prs-1").mkdir(parents=True)
        (tmp_path / "posted/posted-prs-1/posted.json").write_text("[1]")
        human = ("review/human",)
        prs = [raw(1, labels=human), raw(2, labels=human), raw(3)]
        (tmp_path / "prs.json").write_text(json.dumps(prs))
        subprocess.run(
            [
                sys.executable,
                str(SCRIPT),
                "--run-id=7",
                f"--run-url={RUN}",
                '--themes=["slop"]',
                f"--prs={tmp_path / 'prs.json'}",
                f"--reports={tmp_path}",
                "--prompt-result=success",
                f"--posted={tmp_path / 'posted'}",
                f"--record={tmp_path / 'out.json'}",
            ],
            check=True,
            capture_output=True,
        )
        assert json.loads((tmp_path / "out.json").read_text()) == [2]
