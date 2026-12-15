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
from typing import Any

import pytest

import classify
from classify import (
    BOT,
    HUMAN,
    MARKER,
    NO_TIER,
    Raise,
    Surface,
    fence,
    gh_lines,
    needs_human,
    plan_labels,
    read_raise,
    read_surfaces,
    render,
    trust_reasons,
)


def same(name: str) -> Surface:
    return Surface(name=name, status="same", diff="")


ALL_SAME = [same(n) for n in ("oracle", "client-ts", "client-py", "core", "driver")]


def pull(head_repo: str = "synnaxlabs/synnax") -> dict[str, Any]:
    return {
        "head": {"repo": {"full_name": head_repo}},
        "base": {"repo": {"full_name": "synnaxlabs/synnax"}},
    }


def file(name: str, *, patch: str | None = "+x") -> dict[str, Any]:
    return {"filename": name, "status": "modified", "patch": patch}


class TestReadSurfaces:
    """Tests reading the uploaded surface results."""

    def test_reads_status_and_diff(self, tmp_path: Path) -> None:
        (tmp_path / "jobs").write_text("")
        d = tmp_path / "surface-oracle"
        d.mkdir()
        (d / "status").write_text("changed\n")
        (d / "diff").write_text("+a\n")
        surfaces = {s.name: s for s in read_surfaces(tmp_path)}
        assert surfaces["oracle"] == Surface(
            name="oracle", status="changed", diff="+a\n"
        )

    def test_treats_a_missing_report_as_an_error(self, tmp_path: Path) -> None:
        (tmp_path / "jobs").write_text("Compare Core flags and config keys\n")
        surfaces = {s.name: s for s in read_surfaces(tmp_path)}
        assert surfaces["core"].status == "error"

    def test_skips_a_surface_the_run_has_no_job_for(self, tmp_path: Path) -> None:
        (tmp_path / "jobs").write_text("Compare Core flags and config keys\n")
        surfaces = {s.name: s for s in read_surfaces(tmp_path)}
        assert surfaces["core-windows"].status == "skipped"

    def test_reads_the_job_names_of_an_older_run(self, tmp_path: Path) -> None:
        (tmp_path / "jobs").write_text("Compare core\n")
        surfaces = {s.name: s for s in read_surfaces(tmp_path)}
        assert surfaces["core"].status == "error"
        assert surfaces["core-windows"].status == "skipped"

    def test_treats_a_run_with_no_surface_jobs_as_an_error(
        self, tmp_path: Path
    ) -> None:
        (tmp_path / "jobs").write_text("Compare ${{ matrix.title }}\n")
        surfaces = {s.name: s for s in read_surfaces(tmp_path)}
        assert surfaces["core"].status == "error"

    def test_reads_a_skipped_report(self, tmp_path: Path) -> None:
        (tmp_path / "jobs").write_text("Compare Core flags and config keys\n")
        d = tmp_path / "surface-core"
        d.mkdir()
        (d / "status").write_text("skipped\n")
        surfaces = {s.name: s for s in read_surfaces(tmp_path)}
        assert surfaces["core"].status == "skipped"


class TestNeedsHuman:
    """Tests the decision from reports and reasons."""

    def test_is_false_when_nothing_changed(self) -> None:
        assert not needs_human(ALL_SAME, reasons=[])

    def test_is_true_when_a_surface_changed_or_failed(self) -> None:
        assert needs_human(
            [*ALL_SAME, Surface(name="core", status="changed", diff="")],
            reasons=[],
        )
        assert needs_human(
            [*ALL_SAME, Surface(name="core", status="error", diff="")],
            reasons=[],
        )

    def test_is_false_when_a_surface_was_skipped(self) -> None:
        skipped = Surface(name="core", status="skipped", diff="")
        assert not needs_human([*ALL_SAME, skipped], reasons=[])

    def test_is_true_when_a_reason_applies(self) -> None:
        assert needs_human(ALL_SAME, reasons=["fork"])


def plan(
    current: set[str],
    *,
    human: bool,
    raised: Raise | None = None,
    adds: int = 0,
) -> tuple[list[str], list[str], Raise | None]:
    return plan_labels(current, human=human, raised=raised, adds=adds)


FROM_BOT = Raise(tier=BOT, adds=1)


class TestPlanLabels:
    """Tests that the classifier raises a tier and lowers only its own raise."""

    def test_sets_human_removes_bot_and_records_the_raise(self) -> None:
        assert plan({BOT}, human=True, adds=2) == (
            [HUMAN],
            [BOT],
            Raise(tier=BOT, adds=3),
        )

    def test_records_a_raise_from_no_tier(self) -> None:
        assert plan(set(), human=True) == ([HUMAN], [], Raise(tier=NO_TIER, adds=1))

    def test_sets_no_tier_when_none_is_set(self) -> None:
        assert plan(set(), human=False) == ([], [], None)

    def test_never_removes_a_human_tier_it_did_not_add(self) -> None:
        assert plan({HUMAN}, human=False, adds=1) == ([], [], None)
        assert plan({HUMAN, BOT}, human=False, adds=1) == ([], [BOT], None)

    def test_never_removes_human_added_again_after_its_raise(self) -> None:
        assert plan({HUMAN}, human=False, raised=FROM_BOT, adds=2) == ([], [], None)

    def test_lowers_its_own_raise_to_the_tier_before(self) -> None:
        assert plan({HUMAN}, human=False, raised=FROM_BOT, adds=1) == (
            [BOT],
            [HUMAN],
            None,
        )
        assert plan(
            {HUMAN}, human=False, raised=Raise(tier=NO_TIER, adds=1), adds=1
        ) == ([], [HUMAN], None)

    def test_keeps_the_record_while_its_raise_still_applies(self) -> None:
        assert plan({HUMAN}, human=True, raised=FROM_BOT, adds=1) == (
            [],
            [],
            FROM_BOT,
        )

    def test_drops_the_record_once_the_label_is_gone(self) -> None:
        assert plan({BOT}, human=False, raised=FROM_BOT, adds=1) == ([], [], None)

    def test_records_no_raise_for_a_human_tier_already_set(self) -> None:
        assert plan({HUMAN}, human=True, adds=1) == ([], [], None)

    def test_treats_old_human_tiers_as_human(self) -> None:
        assert plan({"review/light"}, human=False) == ([HUMAN], [], None)
        assert plan({"review/thorough", BOT}, human=False) == (
            [HUMAN],
            [BOT],
            None,
        )

    def test_changes_nothing_when_the_label_is_right(self) -> None:
        assert plan({BOT}, human=False) == ([], [], None)


class TestReadRaise:
    """Tests reading the raise record from the comment."""

    def test_reads_the_line_after_the_marker(self) -> None:
        body = f"{MARKER}\n{FROM_BOT.line()}\nrest"
        assert read_raise(body) == FROM_BOT

    def test_ignores_a_record_anywhere_else(self) -> None:
        body = f"{MARKER}\n## Review tier\n+{FROM_BOT.line()}\n"
        assert read_raise(body) is None


class TestTrustReasons:
    """Tests the cases where the reports could be forged."""

    def test_is_empty_for_a_branch_that_leaves_the_classifier_alone(self) -> None:
        assert trust_reasons(pull(), files=[file("core/main.go")]) == []

    def test_flags_a_fork(self) -> None:
        assert trust_reasons(pull("someone/synnax"), files=[]) == [
            "The pull request comes from a fork."
        ]

    def test_flags_a_change_to_a_generator(self) -> None:
        reasons = trust_reasons(pull(), files=[file("scripts/surface_py.py")])
        assert reasons == [
            "The pull request changes the classifier: scripts/surface_py.py."
        ]


class TestRender:
    """Tests the sticky comment."""

    def test_shows_the_tier_and_the_changed_diff(self) -> None:
        surfaces = [
            *ALL_SAME[:4],
            Surface(name="driver", status="changed", diff="+flag --x\n"),
        ]
        body = render(surfaces, reasons=[], kept=False, raised=None, lowered=False)
        assert body.startswith(MARKER)
        assert f"`{HUMAN}`" in body
        assert "| Driver commands and config keys | Changed |" in body
        assert "+flag --x" in body

    def test_explains_a_kept_human_label(self) -> None:
        body = render(ALL_SAME, reasons=[], kept=True, raised=None, lowered=False)
        assert f"## Review tier: `{HUMAN}`" in body
        assert "already set" in body

    def test_lists_trust_reasons(self) -> None:
        body = render(
            ALL_SAME,
            reasons=["The pull request comes from a fork."],
            kept=False,
            raised=None,
            lowered=False,
        )
        assert f"## Review tier: `{HUMAN}`" in body
        assert "- The pull request comes from a fork." in body

    def test_says_the_author_picks_when_nothing_changed(self) -> None:
        assert "## Review tier: the author picks" in render(
            ALL_SAME, reasons=[], kept=False, raised=None, lowered=False
        )

    def test_shows_a_skipped_surface_without_raising_the_tier(self) -> None:
        skipped = Surface(name="core", status="skipped", diff="")
        body = render(
            [*ALL_SAME, skipped], reasons=[], kept=False, raised=None, lowered=False
        )
        assert "## Review tier: the author picks" in body
        assert "Not compared" in body
        assert "<details>" not in body

    def test_fences_a_diff_that_holds_backticks(self) -> None:
        assert fence("+```\n").startswith("````diff")


REPO = "synnaxlabs/synnax"
APP = "classifier-app"
HUMAN_ADDED = {"event": "labeled", "label": {"name": HUMAN}}
LABELS = f"repos/{REPO}/issues/5/labels"
COMMENTS = f"repos/{REPO}/issues/5/comments"
TIMELINE = f"repos/{REPO}/issues/5/timeline"
FILES = f"repos/{REPO}/pulls/5/files"


class FakeGH:
    """Serves pull request 5 through the gh API calls the classifier makes."""

    def __init__(self) -> None:
        self.heads = ["abc", "abc"]
        self.files = ["core/main.go"]
        self.labels: list[str] = []
        self.author = "User"
        self.ref = "fix"
        self.body: str | None = None
        self.issue_labels: dict[int, list[str]] = {}
        self.comments: list[dict[str, Any]] = []
        self.timeline: list[dict[str, Any]] = []
        self.writes: list[tuple[tuple[str, ...], str | None]] = []
        self.reads: list[str] = []

    def __call__(self, *args: str, stdin: str | None = None) -> str:
        if args[:2] == ("api", "--paginate"):
            self.reads.append(args[2])
        if args == ("api", f"repos/{REPO}/pulls/5"):
            same = {"repo": {"full_name": REPO}}
            head = {**same, "sha": self.heads.pop(0), "ref": self.ref}
            labels = [{"name": n} for n in self.labels]
            user = {"type": self.author}
            return json.dumps(
                {
                    "head": head,
                    "base": same,
                    "labels": labels,
                    "user": user,
                    "body": self.body,
                }
            )
        if len(args) == 2 and args[1].startswith(f"repos/{REPO}/issues/"):
            number = int(args[1].rsplit("/", 1)[1])
            if number not in self.issue_labels:
                raise subprocess.CalledProcessError(1, "gh", stderr="HTTP 404")
            names = self.issue_labels[number]
            return json.dumps({"labels": [{"name": n} for n in names]})
        if args[:3] == ("api", "--paginate", f"{TIMELINE}?per_page=100"):
            jq = args[args.index("--jq") + 1]
            return subprocess.run(
                ["jq", "-rc", jq],
                input=json.dumps(self.timeline),
                capture_output=True,
                text=True,
                check=True,
            ).stdout
        if args[:3] == ("api", "--paginate", f"{FILES}?per_page=100"):
            return "".join(json.dumps(file(name)) + "\n" for name in self.files)
        if args[:3] == ("api", "--paginate", f"{COMMENTS}?per_page=100"):
            return "".join(json.dumps(c) + "\n" for c in self.comments)
        self.writes.append((args, stdin))
        return ""


class TestGHLines:
    """Tests reading one JSON value per line of `gh --jq` output."""

    def test_reads_a_value_with_a_unicode_line_separator(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        rows = [{"body": "a\u2028b\u2029c"}, {"body": "d"}]
        out = "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows)
        monkeypatch.setattr(classify, "gh", lambda *_: out)
        assert gh_lines("api") == rows


class TestMain:
    """Tests labeling and commenting on a pull request end to end."""

    @pytest.fixture
    def gh(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> FakeGH:
        for name in classify.SURFACES:
            d = tmp_path / f"surface-{name}"
            d.mkdir()
            (d / "status").write_text("same\n")
        jobs = "".join(f"Compare {title}\n" for title in classify.SURFACES.values())
        (tmp_path / "jobs").write_text(jobs)
        fake = FakeGH()
        monkeypatch.setattr(classify, "gh", fake)
        monkeypatch.setattr(sys, "argv", ["classify.py", str(tmp_path)])
        monkeypatch.setenv("APP", APP)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setenv("HEAD_SHA", "abc")
        monkeypatch.setenv("PR", "5")
        return fake

    @pytest.mark.parametrize(
        ("ref", "body"),
        [
            ("agent/issue-1630-empty-plot", None),
            ("agent/other", "Fixes #1630"),
            ("agent/other", f"Refs https://github.com/{REPO}/issues/1630"),
            ("agent/other", "After #404, fixes #1630"),
        ],
    )
    def test_raises_an_agent_pull_request_for_a_public_issue(
        self, gh: FakeGH, ref: str, body: str | None
    ) -> None:
        gh.author, gh.labels, gh.ref, gh.body = "Bot", [BOT], ref, body
        gh.issue_labels = {1630: ["bug", "agent/start"]}
        classify.main()
        assert ("api", "-X", "POST", LABELS, "-f", f"labels[]={HUMAN}") in [
            args for args, _ in gh.writes
        ]

    @pytest.mark.parametrize(
        ("author", "body"),
        [
            ("User", "Fixes #1630"),
            ("Bot", "Fixes #1631"),
            ("Bot", "Fixes #1631\n<!-- sedosaur_comment -->\nSee #1630"),
        ],
    )
    def test_keeps_the_tier_of_any_other_pull_request(
        self, gh: FakeGH, author: str, body: str
    ) -> None:
        gh.author, gh.labels, gh.body = author, [BOT], body
        gh.issue_labels = {1630: ["agent/start"], 1631: ["flake"]}
        classify.main()
        assert not any(LABELS in args for args, _ in gh.writes)

    def test_keeps_the_tier_of_a_branch_older_than_a_report(
        self, gh: FakeGH, tmp_path: Path
    ) -> None:
        gh.labels = [BOT]
        (tmp_path / "surface-core" / "status").write_text("skipped\n")
        classify.main()
        assert not any(LABELS in args for args, _ in gh.writes)
        assert "Not compared" in str(gh.writes[-1][1])

    def test_raises_when_a_report_is_missing(self, gh: FakeGH, tmp_path: Path) -> None:
        (tmp_path / "surface-core" / "status").unlink()
        classify.main()
        assert any(LABELS in args for args, _ in gh.writes)

    def test_adds_no_label_and_posts_a_comment_when_nothing_changed(
        self, gh: FakeGH
    ) -> None:
        classify.main()
        ((post, body),) = gh.writes
        assert post == ("api", "-X", "POST", COMMENTS, "--input", "-")
        assert body is not None
        assert "the author picks" in json.loads(body)["body"]

    def test_swaps_bot_for_human_and_edits_the_comment_when_a_surface_changed(
        self, gh: FakeGH, tmp_path: Path
    ) -> None:
        (tmp_path / "surface-core" / "status").write_text("changed\n")
        gh.labels = [BOT]
        gh.comments = [{"id": 9, "app": APP, "body": f"{MARKER}\nold"}]
        classify.main()
        assert [args for args, _ in gh.writes] == [
            (
                "api",
                "-X",
                "PATCH",
                f"repos/{REPO}/issues/comments/9",
                "--input",
                "-",
            ),
            ("api", "-X", "POST", LABELS, "-f", f"labels[]={HUMAN}"),
            ("api", "-X", "DELETE", f"{LABELS}/review%2Fbot"),
        ]

    def test_requests_the_reviewer_when_it_raises_a_bot_pull_request(
        self, gh: FakeGH, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        gh.author = "Bot"
        monkeypatch.setenv("REVIEWER", "someone")
        (tmp_path / "surface-core" / "status").unlink()
        classify.main()
        reviewers = f"repos/{REPO}/pulls/5/requested_reviewers"
        assert [args for args, _ in gh.writes if reviewers in args] == [
            ("api", "-X", "POST", reviewers, "-f", "reviewers[]=someone")
        ]

    def test_requests_the_reviewer_for_a_bot_pull_request_already_human(
        self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should ask for a review of a Dependabot pull request, which arrives
        labeled review/human."""
        gh.author = "Bot"
        gh.labels = [HUMAN]
        monkeypatch.setenv("REVIEWER", "someone")
        classify.main()
        reviewers = f"repos/{REPO}/pulls/5/requested_reviewers"
        assert [args for args, _ in gh.writes if reviewers in args] == [
            ("api", "-X", "POST", reviewers, "-f", "reviewers[]=someone")
        ]

    @pytest.mark.parametrize(
        "event",
        [
            {"event": "review_requested", "actor": {"type": "Bot"}},
            {"event": "reviewed", "user": {"type": "User"}},
        ],
    )
    def test_asks_no_reviewer_once_anyone_was_asked_or_reviewed(
        self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch, event: dict[str, Any]
    ) -> None:
        """Should leave a pull request alone after a request, even one a person
        removed or handed to someone else."""
        gh.author = "Bot"
        gh.labels = [HUMAN]
        gh.timeline = [event]
        monkeypatch.setenv("REVIEWER", "someone")
        classify.main()
        assert not any("requested_reviewers" in str(args) for args, _ in gh.writes)

    def test_requests_the_reviewer_after_a_bot_review(
        self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should not count a review that Sedosaur posted."""
        gh.author = "Bot"
        gh.labels = [HUMAN]
        gh.timeline = [
            {"event": "commented"},
            {"event": "reviewed", "user": {"type": "Bot"}},
        ]
        monkeypatch.setenv("REVIEWER", "someone")
        classify.main()
        assert any("requested_reviewers" in str(args) for args, _ in gh.writes)

    def test_reads_the_timeline_once_when_it_asks_for_a_reviewer(
        self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        gh.author = "Bot"
        gh.labels = [HUMAN]
        gh.timeline = [HUMAN_ADDED]
        monkeypatch.setenv("REVIEWER", "someone")
        classify.main()
        assert gh.reads.count(f"{TIMELINE}?per_page=100") == 1
        assert any("requested_reviewers" in str(args) for args, _ in gh.writes)

    def test_reads_each_list_in_pages_of_100(self, gh: FakeGH) -> None:
        classify.main()
        assert sorted(gh.reads) == sorted(
            f"{path}?per_page=100" for path in (FILES, COMMENTS, TIMELINE)
        )

    def test_requests_no_reviewer_for_a_bot_tier(
        self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        gh.author = "Bot"
        gh.labels = [BOT]
        monkeypatch.setenv("REVIEWER", "someone")
        classify.main()
        assert not any("requested_reviewers" in str(args) for args, _ in gh.writes)

    def test_requests_no_reviewer_when_it_raises_a_person_pull_request(
        self, gh: FakeGH, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setenv("REVIEWER", "someone")
        (tmp_path / "surface-core" / "status").unlink()
        classify.main()
        assert not any("requested_reviewers" in str(args) for args, _ in gh.writes)

    def test_adds_no_label_when_only_the_ui_changed(self, gh: FakeGH) -> None:
        gh.files = ["console/a.tsx"]
        classify.main()
        assert [args[3] for args, _ in gh.writes] == [COMMENTS]

    def test_keeps_the_tier_the_author_set_when_nothing_changed(
        self, gh: FakeGH
    ) -> None:
        gh.labels = [BOT]
        classify.main()
        assert [args[3] for args, _ in gh.writes] == [COMMENTS]

    def test_reads_the_number_from_the_environment_first(
        self, gh: FakeGH, tmp_path: Path
    ) -> None:
        (tmp_path / "pr").mkdir()
        (tmp_path / "pr" / "number").write_text("99\n")
        classify.main()
        ((post, _),) = gh.writes
        assert post == ("api", "-X", "POST", COMMENTS, "--input", "-")

    def test_reads_the_number_from_the_results_when_the_environment_has_none(
        self, gh: FakeGH, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        (tmp_path / "pr").mkdir()
        (tmp_path / "pr" / "number").write_text("5\n")
        monkeypatch.setenv("PR", "")
        classify.main()
        ((post, _),) = gh.writes
        assert post == ("api", "-X", "POST", COMMENTS, "--input", "-")

    def test_refuses_a_number_that_is_not_an_integer(
        self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setenv("PR", "5/../../9")
        with pytest.raises(ValueError, match="invalid literal"):
            classify.main()
        assert gh.writes == []

    def test_writes_nothing_when_the_number_names_another_head(
        self, gh: FakeGH
    ) -> None:
        gh.heads = ["def"]
        classify.main()
        assert gh.writes == []

    def test_leaves_an_unchanged_comment_alone(self, gh: FakeGH) -> None:
        classify.main()
        ((_, body),) = gh.writes
        assert body is not None
        gh.comments = [{"id": 9, "app": APP, "body": json.loads(body)["body"]}]
        gh.writes = []
        gh.heads = ["abc", "abc"]
        classify.main()
        assert gh.writes == []

    def test_writes_nothing_when_the_head_moves_during_the_run(
        self, gh: FakeGH
    ) -> None:
        gh.heads = ["abc", "def"]
        classify.main()
        assert gh.writes == []

    def test_records_the_raise_before_it_adds_the_label(
        self, gh: FakeGH, tmp_path: Path
    ) -> None:
        (tmp_path / "surface-core" / "status").write_text("error\n")
        gh.labels = [BOT]
        classify.main()
        assert [args[3] for args, _ in gh.writes][:2] == [COMMENTS, LABELS]
        body = json.loads(str(gh.writes[0][1]))["body"]
        assert body.splitlines()[1] == Raise(tier=BOT, adds=1).line()

    def test_lowers_its_own_raise_once_the_reports_pass(self, gh: FakeGH) -> None:
        """Should undo a raise that a failed report caused, such as a cancelled job."""
        gh.labels = [HUMAN]
        gh.comments = [{"id": 9, "app": APP, "body": f"{MARKER}\n{FROM_BOT.line()}"}]
        gh.timeline = [HUMAN_ADDED]
        classify.main()
        writes = [args for args, _ in gh.writes]
        assert writes[:2] == [
            ("api", "-X", "POST", LABELS, "-f", f"labels[]={BOT}"),
            ("api", "-X", "DELETE", f"{LABELS}/review%2Fhuman"),
        ]
        body = json.loads(str(gh.writes[-1][1]))["body"]
        assert "removed its" in body
        assert "raised-from" not in body

    def test_keeps_human_added_again_after_its_raise(self, gh: FakeGH) -> None:
        """Should keep a label that a person or an agent on the same App added again,
        which is how a reviewer keeps the tier."""
        gh.labels = [HUMAN]
        gh.comments = [{"id": 9, "app": APP, "body": f"{MARKER}\n{FROM_BOT.line()}"}]
        gh.timeline = [
            HUMAN_ADDED,
            {"event": "unlabeled", "label": {"name": HUMAN}},
            HUMAN_ADDED,
        ]
        classify.main()
        assert not any(LABELS in str(args) for args, _ in gh.writes)

    def test_ignores_a_record_in_a_comment_another_account_posted(
        self, gh: FakeGH
    ) -> None:
        """Should not let a person who forges the comment get review/human removed."""
        gh.labels = [HUMAN]
        gh.comments = [{"id": 9, "app": None, "body": f"{MARKER}\n{FROM_BOT.line()}"}]
        gh.timeline = [HUMAN_ADDED]
        classify.main()
        assert [args[3] for args, _ in gh.writes] == [COMMENTS]
