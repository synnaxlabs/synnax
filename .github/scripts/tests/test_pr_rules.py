#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import sys
from datetime import UTC, datetime
from typing import Any

import pytest

import pr_rules
from pr_rules import (
    Parent,
    performance_problem,
    performance_text,
    problems,
    stack_deadline,
    stack_notice,
    stack_problem,
    tier_problem,
)

OLD = "2026-01-01T00:00:00Z"
PLAIN = Parent(number=3, queued=False, stacked_child=False)
QUEUED = Parent(number=3, queued=True, stacked_child=False)
FANNED = Parent(number=3, queued=False, stacked_child=True)


def now() -> str:
    return datetime.now(UTC).isoformat()


def pull(
    *, base: str = "main", stack: Any = None, labels: tuple[str, ...] = ("review/bot",)
) -> dict[str, Any]:
    return {
        "number": 12,
        "base": {"ref": base},
        "stack": stack,
        "labels": [{"name": n} for n in labels],
        "body": "## Performance\n\nNo runtime code path.\n",
        "created_at": OLD,
    }


class TestStackProblem:
    """Tests the rule that a pull request on another branch is in a native stack."""

    @pytest.mark.parametrize("base", ["main", "release/0.62"])
    def test_passes_a_main_or_release_base(self, base: str) -> None:
        assert stack_problem(pull(base=base), parent=None) is None

    def test_passes_a_stacked_child(self) -> None:
        stack = {"id": 1, "base": {"ref": "main"}}
        child = pull(base="sy-1-parent", stack=stack)
        assert stack_problem(child, parent=PLAIN) is None
        assert stack_notice(child, parent=PLAIN) is None

    def test_fails_a_base_chain_and_names_the_link(self) -> None:
        problem = stack_problem(pull(base="sy-1-parent"), parent=PLAIN)
        assert problem is not None
        assert "`sy-1-parent`" in problem
        assert "`gh stack link 3 12`" in problem
        assert stack_notice(pull(base="sy-1-parent"), parent=PLAIN) is None

    def test_passes_a_child_of_a_queued_parent_with_a_notice(self) -> None:
        child = pull(base="sy-1-parent")
        assert stack_problem(child, parent=QUEUED) is None
        notice = stack_notice(child, parent=QUEUED)
        assert notice is not None
        assert "#3" in notice
        assert "`main`" in notice

    def test_fails_a_second_child_of_a_stacked_parent(self) -> None:
        problem = stack_problem(pull(base="sy-1-parent"), parent=FANNED)
        assert problem is not None
        assert "does not branch" in problem
        assert "`main` after #3 merges" in problem
        assert "gh stack link 3" not in problem

    def test_fails_without_a_parent_pull_request(self) -> None:
        problem = stack_problem(pull(base="sy-1-parent"), parent=None)
        assert problem is not None
        assert "`gh stack link`" in problem


class TestTierProblem:
    """Tests the rule of one tier label, and review/human for a schema change."""

    @pytest.mark.parametrize("tier", ["review/bot", "review/human"])
    def test_passes_one_tier(self, tier: str) -> None:
        assert tier_problem([tier, "preview"], files=["core/a.go"]) is None

    def test_fails_no_tier(self) -> None:
        problem = tier_problem(["preview"], files=[])
        assert problem is not None
        assert "no tier label" in problem

    def test_fails_two_tiers(self) -> None:
        problem = tier_problem(["review/bot", "review/human"], files=[])
        assert problem is not None
        assert "`review/bot`, `review/human`" in problem

    def test_fails_an_old_tier(self) -> None:
        assert tier_problem(["review/light"], files=[]) is not None

    def test_fails_a_schema_change_on_review_bot(self) -> None:
        problem = tier_problem(["review/bot"], files=["schemas/arc/graph.oracle"])
        assert problem is not None
        assert "`schemas/arc/graph.oracle`" in problem

    def test_passes_a_schema_change_on_review_human(self) -> None:
        files = ["schemas/arc/graph.oracle"]
        assert tier_problem(["review/human"], files=files) is None

    def test_ignores_schema_docs_and_other_oracle_files(self) -> None:
        files = ["schemas/AGENTS.md", "oracle/lsp/test/names.oracle"]
        assert tier_problem(["review/bot"], files=files) is None

    def test_shortens_a_long_file_list(self) -> None:
        files = [f"schemas/s{i}.oracle" for i in range(7)]
        problem = tier_problem(["review/bot"], files=files)
        assert problem is not None
        assert "and 2 more" in problem


class TestPerformance:
    """Tests the rule of a ## Performance section with text."""

    def test_reads_the_section_up_to_the_next_heading(self) -> None:
        body = "## Description\n\nx\n\n## Performance\n\nFast.\n\n## Review tier\n\ny"
        assert performance_text(body) == "Fast."

    def test_keeps_subheadings_and_tables(self) -> None:
        body = "## Performance\n\n### Go\n\n| a | b |\n"
        assert performance_text(body) == "### Go\n\n| a | b |"

    def test_fails_a_missing_section(self) -> None:
        assert performance_problem("## Description\n\nx") is not None

    def test_fails_an_empty_body(self) -> None:
        assert performance_problem(None) is not None

    def test_fails_a_section_with_only_the_template_comment(self) -> None:
        body = "## Performance\n\n<!-- The cost.\nOr why none. -->\n\n## Review tier\n"
        assert performance_problem(body) is not None

    def test_skips_the_sedosaur_review(self) -> None:
        body = (
            "## Performance\n\n<!-- sedosaur_comment -->\n\n<h2>Score</h2>\n"
            "<!-- /sedosaur_comment -->\n"
        )
        assert performance_problem(body) is not None

    def test_skips_the_greptile_review(self) -> None:
        body = (
            "## Performance\n\n<!-- greptile_comment -->\n<h3>Summary</h3>\nText\n"
            "<!-- /greptile_comment -->\n"
        )
        assert performance_problem(body) is not None

    def test_reads_a_section_after_the_sedosaur_review(self) -> None:
        body = (
            "## Description\n\nx\n\n<!-- sedosaur_comment -->\n<h2>Score</h2>\n"
            "<!-- /sedosaur_comment -->\n\n## Performance\n\nNo runtime code path.\n"
        )
        assert performance_text(body) == "No runtime code path."

    def test_needs_the_heading_on_its_own_line(self) -> None:
        assert performance_problem("No ## Performance here.\n") is not None

    def test_skips_a_heading_in_a_code_block(self) -> None:
        body = (
            "## Description\n\n```\n## Performance\n\nQuoted.\n```\n\n"
            "## Performance\n\n```\n## Not a heading\n```\n\nReal.\n\n## Review tier\n"
        )
        assert performance_text(body) == "```\n## Not a heading\n```\n\nReal."


class TestProblems:
    """Tests that every broken rule is reported."""

    def test_passes_a_good_pull_request(self) -> None:
        assert problems(pull(), files=["core/a.go"], parent=None) == []

    def test_reports_each_broken_rule(self) -> None:
        bad = pull(base="sy-1-parent", labels=())
        bad["body"] = None
        assert len(problems(bad, files=[], parent=PLAIN)) == 3


class TestStackDeadline:
    """Tests the time until which a pull request in no stack is read again."""

    def test_counts_from_the_open(self) -> None:
        deadline = stack_deadline(pull(), window=180, base_changes=[])
        assert deadline == datetime.fromisoformat(OLD).timestamp() + 180

    def test_counts_from_a_later_base_change(self) -> None:
        later = "2026-02-01T00:00:00Z"
        deadline = stack_deadline(pull(), window=180, base_changes=[OLD, later])
        assert deadline == datetime.fromisoformat(later).timestamp() + 180


class TestMain:
    """Tests the reads and the exit status of the command."""

    paths: list[str]
    """The paths that the last run read."""

    def run(
        self,
        monkeypatch: pytest.MonkeyPatch,
        reads: list[dict[str, Any]],
        *argv: str,
        base_changes: str = "",
        parent: dict[str, Any] | None = None,
        orphan: bool = False,
    ) -> None:
        self.paths = []
        node = {
            "number": 3,
            "headRepositoryOwner": {"login": "synnaxlabs"},
            "isInMergeQueue": False,
            "autoMergeRequest": None,
            "stack": None,
            "stackEntry": None,
            **(parent or {}),
        }
        fork = {**node, "number": 4, "headRepositoryOwner": {"login": "fork"}}
        nodes = [fork] if orphan else [fork, node]
        current: dict[str, Any] = {}

        def api(*args: str) -> str:
            if "graphql" in args:
                self.paths.append("graphql")
                if "head=sy-1-parent" in args:
                    pulls = {"pullRequests": {"nodes": nodes}}
                    return json.dumps({"data": {"repository": pulls}})
                assert "number=12" in args
                stack = {"pullRequest": {"stack": current.get("stack")}}
                return json.dumps({"data": {"repository": stack}})
            self.paths.append(args[-3] if "--jq" in args else args[-1])
            path = self.paths[-1].split("?")[0]
            if path.endswith("/files"):
                return "core/a.go\n"
            if path.endswith("/timeline"):
                return base_changes
            current.clear()
            current.update(reads.pop(0) if len(reads) > 1 else reads[0])
            return json.dumps({k: v for k, v in current.items() if k != "stack"})

        monkeypatch.setattr(pr_rules, "api", api)
        monkeypatch.setattr(pr_rules, "STACK_POLL_SECONDS", 0)
        monkeypatch.setenv("GITHUB_REPOSITORY", "synnaxlabs/synnax")
        monkeypatch.setattr(sys, "argv", ["pr_rules.py", "12", *argv])
        pr_rules.main()

    def test_reads_lists_in_pages_of_100(self, monkeypatch: pytest.MonkeyPatch) -> None:
        with pytest.raises(SystemExit):
            self.run(monkeypatch, [pull(base="sy-1-parent")], "180")
        ends = ("/files", "/timeline")
        lists = [p for p in self.paths if p.split("?")[0].endswith(ends)]
        assert len(lists) == 2
        assert all(p.endswith("?per_page=100") for p in lists)

    def test_passes(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.run(monkeypatch, [pull()])
        assert "#12 follows" in capsys.readouterr().out

    def test_fails_with_one_error_per_rule(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        with pytest.raises(SystemExit) as exit:
            self.run(monkeypatch, [pull(base="sy-1-parent")])
        assert exit.value.code == 1
        out = capsys.readouterr().out
        assert out.count("::error::") == 1
        assert "gh stack link 3 12" in out

    def test_passes_a_child_of_a_parent_in_the_merge_queue(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        queued = {"isInMergeQueue": True}
        self.run(monkeypatch, [pull(base="sy-1-parent")], parent=queued)
        out = capsys.readouterr().out
        assert "::notice::The parent #3" in out
        assert "::error::" not in out
        assert "#12 follows" in out

    def test_passes_a_child_of_a_parent_on_auto_merge(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        auto = {"autoMergeRequest": {"enabledAt": OLD}}
        self.run(monkeypatch, [pull(base="sy-1-parent")], parent=auto)
        out = capsys.readouterr().out
        assert "::notice::The parent #3" in out
        assert "#12 follows" in out

    def test_fails_a_second_child_of_a_stacked_parent(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        stacked = {"stack": {"size": 2}, "stackEntry": {"position": 1}}
        with pytest.raises(SystemExit):
            self.run(monkeypatch, [pull(base="sy-1-parent")], parent=stacked)
        assert "does not branch" in capsys.readouterr().out

    def test_names_the_link_for_the_top_of_a_stack(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        top = {"stack": {"size": 2}, "stackEntry": {"position": 2}}
        with pytest.raises(SystemExit):
            self.run(monkeypatch, [pull(base="sy-1-parent")], parent=top)
        assert "gh stack link 3 12" in capsys.readouterr().out

    def test_passes_a_stack_that_only_graphql_returns(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.run(monkeypatch, [pull(base="sy-1-parent", stack={"id": "PRS_1"})])
        assert "#12 follows" in capsys.readouterr().out

    def test_fails_without_an_open_parent(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        with pytest.raises(SystemExit):
            self.run(monkeypatch, [pull(base="sy-1-parent")], orphan=True)
        out = capsys.readouterr().out
        assert "Link it to its parent: `gh stack link`." in out

    def test_reads_again_until_the_stack_is_linked(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        unlinked = pull(base="sy-1-parent")
        unlinked["created_at"] = now()
        linked = {**unlinked, "stack": {"id": 1}}
        self.run(monkeypatch, [unlinked, linked], "180")
        assert "#12 follows" in capsys.readouterr().out

    def test_waits_after_a_base_change(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        linked = pull(base="sy-1-parent", stack={"id": 1})
        reads = [pull(base="sy-1-parent"), linked]
        self.run(monkeypatch, reads, "180", base_changes=f"{OLD}\n{now()}\n")
        assert "#12 follows" in capsys.readouterr().out

    def test_does_not_wait_past_the_window(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        linked = pull(base="sy-1-parent", stack={"id": 1})
        with pytest.raises(SystemExit):
            self.run(monkeypatch, [pull(base="sy-1-parent"), linked], "180")
        assert "gh stack link 3 12" in capsys.readouterr().out
