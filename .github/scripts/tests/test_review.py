#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import dataclasses
import json
import subprocess
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH as Executable, stub_env, write_stubs

from review import (
    Finding,
    Fix,
    Review,
    Target,
    authority,
    comments,
    dismissals,
    gh as call_gh,
    outside_findings,
    parse,
    post,
    render,
    replies,
    reviewed,
)

REPO = "synnaxlabs/synnax"
TARGET = Target(
    repo=REPO,
    pr=7,
    head="head",
    base="base",
    check_run=55,
    run_url="https://github.com/synnaxlabs/synnax/actions/runs/1",
    bot="sedosaur",
)
# Lines 1-4 and 21-22 of the new file are in the diff.
PATCH = (
    "@@ -1,3 +1,4 @@\n one\n-two\n+two\n+three\n four\n@@ -20,2 +21,2 @@\n ctx\n+new"
)
OUTSIDE = "<!-- sedosaur_outside_diff -->"
GREPTILE = "<!-- greptile_comment -->\nGreptile's summary\n<!-- /greptile_comment -->"
MESSAGE = "[ci] Bound MQTT samples and give each discovery request a deadline"


def finding(path: str = "a.go", line: int = 2, **kw: Any) -> Finding:
    fields: dict[str, Any] = {
        "severity": "P1",
        "title": "Samples return old data",
        "body": "It reads the oldest record.",
    }
    return Finding(**(fields | kw), path=path, line=line)


def review(*findings: Finding, score: int = 4, fixed: tuple[Fix, ...] = ()) -> Review:
    return Review(
        score=score,
        verdict="One finding should be fixed before merge.",
        summary=["Bounds the samples."],
        findings=list(findings),
        fixed=list(fixed),
    )


def record(
    *findings: Finding, score: int = 4, fixed: tuple[Fix, ...] = ()
) -> dict[str, Any]:
    """The record of a run whose review has findings."""
    return {
        "at": "2026-11-08T05:00:00+00:00",
        "pr": 7,
        "review": dataclasses.asdict(review(*findings, score=score, fixed=fixed)),
    }


def lines(items: list[dict[str, Any]]) -> str:
    """The items one per line, with non-ASCII text left raw as `gh --jq` leaves it."""
    return "".join(json.dumps(i, ensure_ascii=False) + "\n" for i in items)


class FakeGH:
    """Serves pull request 7 through the gh calls the poster makes, and records each
    write."""

    def __init__(self) -> None:
        self.files: list[dict[str, Any]] = [
            {"filename": "a.go", "patch": PATCH},
            {"filename": "image.png", "patch": None},
        ]
        self.threads: list[dict[str, Any]] = []
        self.later: list[dict[str, Any]] | None = None
        """The threads after the first read, if they changed."""
        self.runs: list[dict[str, Any]] = []
        self.edits: list[dict[str, Any]] = []
        self.comments: list[dict[str, Any]] = []
        self.body = "Fixes the thing."
        self.writes: list[tuple[str, str, dict[str, Any]]] = []
        self.head = "head"
        """The head of the pull request now."""
        self.status = "ahead"
        """How the head of the pull request now compares to the reviewed head."""
        self.mutations: list[tuple[str, ...]] = []
        self.reads: list[tuple[str, ...]] = []
        """The arguments of each call that is not a write."""

    def __call__(self, *args: str, stdin: str | None = None) -> str:
        if args[:2] == ("api", "-X"):
            assert stdin is not None
            self.writes.append((args[2], args[3], json.loads(stdin)))
            return ""
        self.reads.append(args)
        path = args[2] if args[1] == "--paginate" else args[1]
        if path == f"repos/{REPO}/compare/main...head":
            return lines(self.files)
        if path == f"repos/{REPO}/compare/head...{self.head}":
            return self.status + "\n"
        if path == "graphql":
            query = next(a for a in args if a.startswith("query="))
            if "userContentEdits" in query:
                return lines(self.edits)
            if query.startswith("query=mutation"):
                self.mutations.append(args)
                return ""
            threads = self.threads
            if self.later is not None:
                self.threads = self.later
            return lines(threads)
        if path == f"repos/{REPO}/check-runs/55":
            return "7:main\n"
        if path.startswith(f"repos/{REPO}/commits/head/check-runs?"):
            return lines(self.runs)
        if path == f"repos/{REPO}/issues/7/comments":
            return lines(self.comments)
        if path.startswith(f"repos/{REPO}/collaborators/"):
            return ("write" if path.endswith("/member/permission") else "read") + "\n"
        if path == f"repos/{REPO}/commits/head":
            return MESSAGE + "\n"
        if path == f"repos/{REPO}/pulls/7":
            if ".head.sha, .base.ref" in args:
                return f"{self.head}\nmain\n"
            if ".base.ref" in args:
                return "main\n"
            return (self.head if ".head.sha" in args else self.body) + "\n"
        raise AssertionError(f"unexpected gh call: {args}")

    def read(self, path: str) -> int:
        """Returns how many reads asked for path."""
        return sum(1 for a in self.reads if path in a)

    def written(self, method: str, path: str) -> list[dict[str, Any]]:
        return [
            p for m, at, p in self.writes if (m, at) == (method, f"repos/{REPO}/{path}")
        ]


@pytest.fixture
def gh() -> FakeGH:
    return FakeGH()


class TestParse:
    """Tests building a review from the JSON the reviewer writes."""

    def test_should_build_a_review_with_its_findings(self) -> None:
        data = {
            "score": 3,
            "verdict": "Unsafe.",
            "summary": ["Adds a cache."],
            "findings": [
                {
                    "severity": "P0",
                    "title": "Leak",
                    "body": "The cache never evicts.",
                    "path": "x.go",
                    "line": 9,
                    "start_line": 7,
                    "rule": "AGENTS.md",
                }
            ],
            "fixed": [{"path": "y.go", "title": "Race", "reason": "z.go locks it."}],
        }
        got = parse(data)
        assert got.score == 3
        assert got.findings[0].lines == range(7, 10)
        assert got.findings[0].rule == "AGENTS.md"
        assert got.fixed == [Fix(path="y.go", title="Race", reason="z.go locks it.")]

    @pytest.mark.parametrize(
        ("change", "error"),
        [
            ({"score": 6}, "score 6 is not between 1 and 5"),
            ({"severity": "P3"}, "severity 'P3' is not one of"),
            ({"start_line": 0}, "lines 0-9 of x.go are invalid"),
            ({"line": 0}, "lines None-0 of x.go are invalid"),
            ({"line": -1}, "lines None--1 of x.go are invalid"),
            ({"line": 0, "start_line": 9}, "lines 0-9 of x.go are invalid"),
        ],
    )
    def test_should_reject_values_out_of_range(
        self, change: dict[str, Any], error: str
    ) -> None:
        f = {"severity": "P1", "title": "T", "body": "B", "path": "x.go", "line": 9}
        top = {"score": change.pop("score", 4)}
        rest = {"verdict": "V", "summary": [], "findings": [f | change], "fixed": []}
        data = top | rest
        with pytest.raises(ValueError, match=error):
            parse(data)

    def test_should_put_reversed_lines_in_order(self) -> None:
        f = finding(line=66, start_line=89, suggestion="x")
        data = dataclasses.asdict(review(f, score=3))
        want = dataclasses.replace(f, start_line=66, line=89)
        assert parse(data) == review(want, score=3)

    def test_should_reject_an_unknown_field(self) -> None:
        f = {"severity": "P1", "title": "T", "body": "B", "path": "x.go", "line": 9}
        data = {
            "score": 4,
            "verdict": "V",
            "summary": [],
            "findings": [f | {"x": 1}],
            "fixed": [],
        }
        with pytest.raises(TypeError, match="unexpected keyword argument 'x'"):
            parse(data)


class TestInlineFindings:
    """Tests posting findings on lines of the diff as review threads."""

    def test_should_post_them_as_one_review_of_the_head(self, gh: FakeGH) -> None:
        fix = finding(line=3, start_line=2, suggestion="two\nthree", rule="AGENTS.md")
        post(record(fix, finding(line=22, title="Other")), target=TARGET, gh=gh)
        [posted] = gh.written("POST", "pulls/7/reviews")
        assert posted["commit_id"] == "head"
        assert posted["event"] == "COMMENT"
        first, second = posted["comments"]
        assert {k: v for k, v in first.items() if k != "body"} == {
            "path": "a.go",
            "line": 3,
            "side": "RIGHT",
            "start_line": 2,
            "start_side": "RIGHT",
        }
        assert second["line"] == 22
        assert "start_line" not in second
        assert first["body"].startswith('<img alt="P1" src="')
        assert "**Samples return old data**" in first["body"]
        assert "```suggestion\ntwo\nthree\n```" in first["body"]
        rule = f"[`AGENTS.md`](https://github.com/{REPO}/blob/head/AGENTS.md)"
        assert rule in first["body"]

    def test_should_post_one_with_reversed_lines(self, gh: FakeGH) -> None:
        post(record(finding(line=2, start_line=3)), target=TARGET, gh=gh)
        [posted] = gh.written("POST", "pulls/7/reviews")
        [comment] = posted["comments"]
        assert (comment["start_line"], comment["line"]) == (2, 3)

    def test_should_post_them_on_a_head_that_a_push_kept(self, gh: FakeGH) -> None:
        gh.head = "newer"
        post(record(finding()), target=TARGET, gh=gh)
        [posted] = gh.written("POST", "pulls/7/reviews")
        assert posted["commit_id"] == "head"

    def test_should_count_a_line_with_a_form_feed_once(self, gh: FakeGH) -> None:
        patch = "@@ -0,0 +1,2 @@\n+one\f two\n+three"
        gh.files.append({"filename": "b.go", "patch": patch})
        found = [finding(path="b.go", line=n, title=f"T{n}") for n in (2, 3)]
        post(record(*found), target=TARGET, gh=gh)
        [posted] = gh.written("POST", "pulls/7/reviews")
        assert [c["line"] for c in posted["comments"]] == [2]

    def test_should_post_nothing_on_a_head_a_force_push_dropped(
        self, gh: FakeGH
    ) -> None:
        gh.head, gh.status = "newer", "diverged"
        post(record(finding()), target=TARGET, gh=gh)
        [(method, path, payload)] = gh.writes
        assert (method, path) == ("PATCH", f"repos/{REPO}/check-runs/55")
        assert payload["conclusion"] == "neutral"

    def test_should_fence_a_suggestion_past_its_own_backticks(self, gh: FakeGH) -> None:
        post(record(finding(suggestion="x := `a````")), target=TARGET, gh=gh)
        [posted] = gh.written("POST", "pulls/7/reviews")
        assert "`````suggestion\nx := `a````\n`````" in posted["comments"][0]["body"]

    def test_should_skip_a_finding_an_open_thread_of_the_bot_holds(
        self, gh: FakeGH
    ) -> None:
        gh.threads = [thread("sedosaur")]
        post(record(finding()), target=TARGET, gh=gh)
        assert gh.written("POST", "pulls/7/reviews") == []

    def test_should_read_a_thread_with_a_unicode_line_separator(
        self, gh: FakeGH
    ) -> None:
        gh.threads = [thread("sedosaur", "Text such as `1\u2028h` fails.")]
        post(record(finding()), target=TARGET, gh=gh)
        assert gh.written("POST", "pulls/7/reviews") == []

    def test_should_edit_an_open_thread_whose_severity_changed(
        self, gh: FakeGH
    ) -> None:
        gh.threads = [posted(finding())]
        moved = finding(severity="P2", body="New text.", suggestion="four")
        post(record(moved), target=TARGET, gh=gh)
        [edit] = gh.written("PATCH", "pulls/comments/9")
        first, rest = edit["body"].split("\n", 1)
        assert first.startswith('<img alt="P2" src="')
        assert first.endswith("**Samples return old data**")
        assert rest == gh.threads[0]["comments"][0]["body"].split("\n", 1)[1]
        assert gh.written("POST", "pulls/7/reviews") == []

    def test_should_leave_an_open_thread_whose_heading_is_the_same(
        self, gh: FakeGH
    ) -> None:
        gh.threads = [posted(finding())]
        post(record(finding()), target=TARGET, gh=gh)
        assert gh.written("PATCH", "pulls/comments/9") == []

    @pytest.mark.parametrize("path", ["a.go", "image.png"])
    def test_should_post_one_off_the_changed_lines_as_a_file_thread(
        self, gh: FakeGH, path: str
    ) -> None:
        post(record(finding(path=path, line=10)), target=TARGET, gh=gh)
        assert gh.written("POST", "pulls/7/reviews") == []
        [posted] = gh.written("POST", "pulls/7/comments")
        assert {k: v for k, v in posted.items() if k != "body"} == {
            "commit_id": "head",
            "path": path,
            "subject_type": "file",
        }
        heading, where, _ = posted["body"].split("\n\n", 2)
        assert heading.endswith("**Samples return old data**")
        assert where == f"[`{path}:10`](https://github.com/{REPO}/blob/head/{path}#L10)"
        assert gh.written("POST", "issues/7/comments") == []

    def test_should_skip_a_file_finding_an_open_thread_of_the_bot_holds(
        self, gh: FakeGH
    ) -> None:
        gh.threads = [thread("sedosaur")]
        post(record(finding(line=10)), target=TARGET, gh=gh)
        assert gh.written("POST", "pulls/7/comments") == []

    def test_should_post_a_finding_of_a_resolved_thread(self, gh: FakeGH) -> None:
        gh.threads = [thread("sedosaur", resolved=True)]
        post(record(finding()), target=TARGET, gh=gh)
        assert len(gh.written("POST", "pulls/7/reviews")) == 1

    def test_should_post_a_finding_another_author_raised(self, gh: FakeGH) -> None:
        gh.threads = [thread("greptile-apps")]
        post(record(finding()), target=TARGET, gh=gh)
        assert len(gh.written("POST", "pulls/7/reviews")) == 1


class TestSettledThreads:
    """Tests resolving the threads whose findings a review marks fixed."""

    FIXED = Fix(path="a.go", title="Samples return old data", reason="b.go sorts them.")

    @pytest.fixture(autouse=True)
    def earlier(self, gh: FakeGH) -> None:
        gh.threads = [thread("sedosaur")]

    def test_should_resolve_one_marked_fixed_with_the_reason(self, gh: FakeGH) -> None:
        post(record(finding(title="Other"), fixed=(self.FIXED,)), target=TARGET, gh=gh)
        resolve, reply = gh.mutations
        assert "resolveReviewThread" in resolve[3]
        assert "t=T" in reply
        assert "b=The review of head finds this fixed: b.go sorts them." in reply

    def test_should_keep_one_the_review_omits(self, gh: FakeGH) -> None:
        post(record(), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_keep_one_fixed_in_another_file(self, gh: FakeGH) -> None:
        other = dataclasses.replace(self.FIXED, path="b.go")
        post(record(fixed=(other,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_keep_one_when_the_pull_request_moved_on(self, gh: FakeGH) -> None:
        gh.head = "newer"
        post(record(fixed=(self.FIXED,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_keep_one_the_review_still_reports(self, gh: FakeGH) -> None:
        post(record(finding(), fixed=(self.FIXED,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_keep_one_whose_title_holds_asterisks(self, gh: FakeGH) -> None:
        f = finding(title="Leaks `**kwargs`")
        gh.threads = [posted(f)]
        title = render.title(render.heading(f))
        assert title is not None
        fixed = dataclasses.replace(self.FIXED, title=title)
        post(record(f, fixed=(fixed,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_keep_one_still_reported_outside_the_diff(self, gh: FakeGH) -> None:
        post(record(finding(line=10), fixed=(self.FIXED,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_keep_one_a_member_dismissed(self, gh: FakeGH) -> None:
        gh.threads = [thread("sedosaur", "@sedosaur dismiss")]
        post(record(fixed=(self.FIXED,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_skip_a_resolved_thread(self, gh: FakeGH) -> None:
        gh.threads = [thread("sedosaur", resolved=True)]
        post(record(fixed=(self.FIXED,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_skip_a_thread_of_another_author(self, gh: FakeGH) -> None:
        gh.threads = [thread("greptile-apps")]
        post(record(fixed=(self.FIXED,)), target=TARGET, gh=gh)
        assert gh.mutations == []

    def test_should_complete_the_review_when_a_resolve_fails(
        self, gh: FakeGH, capsys: pytest.CaptureFixture[str]
    ) -> None:
        def fail(*args: str, stdin: str | None = None) -> str:
            if any("resolveReviewThread" in a for a in args):
                raise subprocess.CalledProcessError(1, "gh")
            return gh(*args, stdin=stdin)

        post(record(fixed=(self.FIXED,)), target=TARGET, gh=fail)
        assert gh.written("PATCH", "check-runs/55")[-1]["conclusion"] == "success"
        assert "::warning::Could not resolve settled threads" in capsys.readouterr().err


class TestDismissedFindings:
    """Tests leaving out the findings that a member dismissed."""

    def test_should_leave_out_a_dismissed_finding(self, gh: FakeGH) -> None:
        gh.threads = [thread("sedosaur", "@sedosaur dismiss", resolved=True)]
        post(
            record(finding(), finding(severity="P2", title="Nit")), target=TARGET, gh=gh
        )
        [posted] = gh.written("POST", "pulls/7/reviews")
        assert [c["body"].count("**Nit**") for c in posted["comments"]] == [1]
        [recorded, _] = gh.written("PATCH", "check-runs/55")
        assert recorded["output"]["title"] == "Confidence Score: 4/5"
        assert render.listed(recorded["output"]["text"]) == {("a.go", "Nit")}

    def test_should_leave_out_a_finding_dismissed_outside_the_diff(
        self, gh: FakeGH
    ) -> None:
        answer = {"comment": 3, "path": "a.go", "title": "Samples return old data"}
        body = f"<!-- sedosaur_answer {json.dumps(answer | {'reason': ''})} -->"
        gh.comments = [{"id": 4, "login": "sedosaur[bot]", "body": body}]
        post(record(finding()), target=TARGET, gh=gh)
        [recorded, _] = gh.written("PATCH", "check-runs/55")
        assert recorded["output"]["title"] == "Confidence Score: 5/5"

    def test_should_score_5_when_every_finding_is_dismissed(self, gh: FakeGH) -> None:
        gh.threads = [thread("sedosaur", "@sedosaur dismiss", resolved=True)]
        post(record(finding()), target=TARGET, gh=gh)
        assert gh.written("POST", "pulls/7/reviews") == []
        [recorded, _] = gh.written("PATCH", "check-runs/55")
        assert recorded["output"]["title"] == "Confidence Score: 5/5"
        assert recorded["output"]["summary"] == (
            "Every finding of the review is dismissed or withdrawn.\n\nFindings: none."
        )

    def test_should_score_the_head_5_after_a_dismissal_while_posting(
        self, gh: FakeGH
    ) -> None:
        gh.threads = [thread("sedosaur")]
        gh.later = [thread("sedosaur", "@sedosaur dismiss", resolved=True)]
        gh.runs = [
            {
                "name": "Sedosaur Review",
                "app": {"slug": "sedosaur"},
                "external_id": "7:main",
                "started_at": "2026-11-08T05:00:00Z",
                "conclusion": "success",
                "output": render.check(review(finding())),
            }
        ]
        post(record(finding()), target=TARGET, gh=gh)
        [check] = gh.written("POST", "check-runs")
        assert check["output"]["title"] == "Confidence Score: 5/5"
        assert check["external_id"] == "7:main"

    def test_should_keep_the_review_when_the_late_read_fails(
        self, gh: FakeGH, capsys: pytest.CaptureFixture[str]
    ) -> None:
        def fail(*args: str, stdin: str | None = None) -> str:
            if args[1] == f"repos/{REPO}/check-runs/55":
                raise subprocess.CalledProcessError(1, ["gh", *args])
            return gh(*args, stdin=stdin)

        post(record(finding()), target=TARGET, gh=fail)
        [recorded, _] = gh.written("PATCH", "check-runs/55")
        assert recorded["output"]["title"] == "Confidence Score: 4/5"
        assert "::warning::Could not read dismissals" in capsys.readouterr().err

    def test_should_keep_a_finding_whose_dismissal_is_quoted(self, gh: FakeGH) -> None:
        reply = "> reply `@sedosaur dismiss` and a reason\n\nNo, I disagree."
        gh.threads = [thread("sedosaur", reply)]
        post(record(finding()), target=TARGET, gh=gh)
        [recorded, _] = gh.written("PATCH", "check-runs/55")
        assert recorded["output"]["title"] == "Confidence Score: 4/5"


class TestOutsideFindings:
    """Tests listing findings off the diff in the bot's one outside-diff comment."""

    def test_should_post_them_in_a_new_comment(self, gh: FakeGH) -> None:
        post(record(finding(path="b.go", line=1, title="Gone")), target=TARGET, gh=gh)
        assert gh.written("POST", "pulls/7/reviews") == []
        assert gh.written("POST", "pulls/7/comments") == []
        [comment] = gh.written("POST", "issues/7/comments")
        body = comment["body"]
        assert body.startswith(OUTSIDE)
        assert "These findings could not be posted inline." in body
        assert f"[`b.go:1`](https://github.com/{REPO}/blob/head/b.go#L1)" in body
        assert "**Gone**" in body

    def test_should_edit_the_bot_comment_when_none_remain(self, gh: FakeGH) -> None:
        gh.comments = [
            {"id": 8, "login": "greptile-apps[bot]", "body": OUTSIDE},
            {"id": 9, "login": "sedosaur[bot]", "body": f"{OUTSIDE}\nold"},
        ]
        post(record(finding()), target=TARGET, gh=gh)
        [edit] = gh.written("PATCH", "issues/comments/9")
        assert "No findings outside the diff remain." in edit["body"]
        assert gh.written("POST", "issues/7/comments") == []

    def test_should_read_back_the_findings_the_comment_lists(self, gh: FakeGH) -> None:
        later = finding(path="b/c d.go", title="Later [x]")
        body = render.outside([finding(line=10), later], blob="https://github.com/b")
        gh.comments = [{"id": 9, "login": "sedosaur[bot]", "body": body}]
        found = outside_findings(TARGET, gh)
        assert found == {("a.go", "Samples return old data"), ("b/c d.go", "Later [x]")}

    def test_should_post_no_comment_when_none_is_needed(self, gh: FakeGH) -> None:
        post(record(finding()), target=TARGET, gh=gh)
        assert [w for w in gh.writes if "/comments" in w[1]] == []


class TestSummary:
    """Tests the summary that heads the pull request body."""

    def test_should_append_it_and_count_the_first_review(self, gh: FakeGH) -> None:
        post(record(finding()), target=TARGET, gh=gh)
        [edit] = gh.written("PATCH", "pulls/7")
        body = edit["body"]
        assert body.startswith("Fixes the thing.\n\n<!-- sedosaur_comment -->")
        assert 'alt="4 of 5"' in body
        assert "</picture> Confidence Score: 4/5</h2>" in body
        assert "<!-- sedosaur_confidence_score:4 -->" in body
        label = "\\[ci\\] Bound MQTT samples and give each..."
        commit = f"https://github.com/{REPO}/commit/head"
        assert f"Reviews (1) · Last reviewed commit: [{label}]({commit})" in body
        assert body.endswith("<!-- /sedosaur_comment -->\n")

    def test_should_list_each_finding_with_a_link(self, gh: FakeGH) -> None:
        post(
            record(finding(), finding(path="b.go", line=9, title="Gone")),
            target=TARGET,
            gh=gh,
        )
        [edit] = gh.written("PATCH", "pulls/7")
        body = edit["body"]
        blob = f"https://github.com/{REPO}/blob/head"
        assert '1. <img alt="P1"' in body
        assert f"**Samples return old data** [`a.go:2`]({blob}/a.go#L2)" in body
        assert '2. <img alt="P1"' in body
        assert f"**Gone** [`b.go:9`]({blob}/b.go#L9)" in body
        assert body.index("<h3>Findings</h3>") < body.index("<h3>Summary</h3>")

    def test_should_encode_a_path_in_a_link(self, gh: FakeGH) -> None:
        gh.files.append({"filename": "lv/Synnax Client.lvclass", "patch": PATCH})
        spaced = finding(path="lv/Synnax Client.lvclass", rule="docs/My Rules.md")
        post(record(spaced, finding(path="old file.go", line=9)), target=TARGET, gh=gh)
        blob = f"https://github.com/{REPO}/blob/head"
        [edit] = gh.written("PATCH", "pulls/7")
        link = f"[`lv/Synnax Client.lvclass:2`]({blob}/lv/Synnax%20Client.lvclass#L2)"
        assert link in edit["body"]
        [posted] = gh.written("POST", "pulls/7/reviews")
        rule = f"[`docs/My Rules.md`]({blob}/docs/My%20Rules.md)"
        assert rule in posted["comments"][0]["body"]
        [comment] = gh.written("POST", "issues/7/comments")
        assert f"({blob}/old%20file.go#L9)" in comment["body"]

    def test_should_list_no_findings_when_there_are_none(self, gh: FakeGH) -> None:
        post(record(score=5), target=TARGET, gh=gh)
        [edit] = gh.written("PATCH", "pulls/7")
        assert "<h3>Findings</h3>" not in edit["body"]

    def test_should_replace_it_in_place_and_count_each_review(self, gh: FakeGH) -> None:
        old = "\n".join(
            [
                "<!-- sedosaur_comment -->",
                "<sub>Reviews (2)</sub>",
                "<!-- /sedosaur_comment -->",
            ]
        )
        gh.body = f"Fixes the thing.\n\n{old}\n\n{GREPTILE}"
        post(record(score=5), target=TARGET, gh=gh)
        [edit] = gh.written("PATCH", "pulls/7")
        body = edit["body"]
        assert body.count("<!-- sedosaur_comment -->") == 1
        assert "Reviews (3)" in body
        assert body.endswith(f"<!-- /sedosaur_comment -->\n\n{GREPTILE}")

    def test_should_complete_the_check_run_with_the_score(self, gh: FakeGH) -> None:
        post(
            record(finding(), finding(severity="P2", title="Nit")), target=TARGET, gh=gh
        )
        [recorded, done] = gh.written("PATCH", "check-runs/55")
        assert done["status"] == "completed"
        assert done["conclusion"] == "success"
        assert recorded["output"]["title"] == "Confidence Score: 4/5"
        assert recorded["output"]["summary"].endswith("Findings: 1 P1, 1 P2.")
        assert render.listed(recorded["output"]["text"]) == {
            ("a.go", "Samples return old data"),
            ("a.go", "Nit"),
        }

    def test_should_write_the_output_before_linking(self, gh: FakeGH) -> None:
        post(record(finding()), target=TARGET, gh=gh)
        patches = [(at, p) for m, at, p in gh.writes if m == "PATCH"]
        run, body = f"repos/{REPO}/check-runs/55", f"repos/{REPO}/pulls/7"
        assert [at for at, _ in patches] == [run, body, run]
        assert list(patches[0][1]) == ["output"]
        assert gh.writes[0][:2] == ("PATCH", run)

    def test_should_keep_the_text_when_it_completes_the_check_run(
        self, gh: FakeGH
    ) -> None:
        post(record(finding()), target=TARGET, gh=gh)
        [recorded, done] = gh.written("PATCH", "check-runs/55")
        assert done == {
            "status": "completed",
            "conclusion": "success",
            "output": recorded["output"],
        }
        assert render.RULES in done["output"]["text"]


class TestListing:
    """Tests the hidden list of findings in the text of a check run."""

    def test_should_read_back_what_it_wrote(self) -> None:
        text = "Above.\n" + render.listing([finding(title="A --> B")]) + "\nBelow."
        assert text.count("-->") == 1
        assert render.listed(text) == {("a.go", "A --> B")}

    def test_should_read_an_empty_list(self) -> None:
        assert render.listed(render.listing([])) == set()

    def test_should_read_none_from_a_text_without_a_list(self) -> None:
        assert render.listed("Findings: 1 P1.") is None


def thread(login: str, *replies: str, resolved: bool = False) -> dict[str, Any]:
    def comment(body: str, kind: str, author: str) -> dict[str, Any]:
        who = {"__typename": kind, "login": author}
        return {"databaseId": 9, "author": who, "body": body}

    body = "<picture></picture> **Samples return old data**\n\nOld text."
    comments = [comment(body, "Bot", login)]
    comments += [comment(r, "User", "member") for r in replies]
    return {"id": "T", "path": "a.go", "resolved": resolved, "comments": comments}


def posted(f: Finding) -> dict[str, Any]:
    """An open thread of the bot that holds a finding as the poster wrote it."""
    th = thread("sedosaur")
    th["comments"][0]["body"] = render.comment(f, blob="https://github.com/b")
    return th


def summary_edit(commit: str, login: str = "sedosaur") -> dict[str, Any]:
    block = f"[c](https://github.com/{REPO}/commit/{commit})"
    body = f"Fixes A.\n<!-- sedosaur_comment -->\n{block}\n<!-- /sedosaur_comment -->"
    return {"editor": {"__typename": "Bot", "login": login}, "diff": body}


class TestReviewed:
    """Tests reading the commits that the bot reviewed."""

    def test_should_list_them_newest_first_once_each(self, gh: FakeGH) -> None:
        a, b = "a" * 40, "b" * 40
        gh.edits = [summary_edit(b), summary_edit(a), summary_edit(b)]
        assert reviewed(TARGET, gh) == [b, a]

    def test_should_skip_an_edit_by_a_person_named_like_the_bot(
        self, gh: FakeGH
    ) -> None:
        edit = summary_edit("a" * 40)
        edit["editor"]["__typename"] = "User"
        gh.edits = [edit]
        assert reviewed(TARGET, gh) == []

    def test_should_skip_an_edit_by_another_author(self, gh: FakeGH) -> None:
        gh.edits = [summary_edit("a" * 40, login="pat"), {"editor": None, "diff": None}]
        assert reviewed(TARGET, gh) == []


def conversation(id: int, body: str, login: str, kind: str = "User") -> dict[str, Any]:
    """A comment on the pull request in the shape that `comments` serves."""
    return {
        "id": id,
        "login": login if kind == "User" else f"{login}[bot]",
        "author": {"__typename": kind, "login": login},
        "body": body,
    }


class TestReplies:
    """Tests reading the comments on the pull request that mention the bot."""

    def test_should_keep_those_of_members_and_agents(self, gh: FakeGH) -> None:
        member = conversation(1, "@sedosaur `b.go:3` checks it.", "member")
        agent = conversation(2, "@Sedosaur `b.go:3` checks it.", "synnax-codex", "Bot")
        gh.comments = [
            member,
            conversation(3, "@sedosaur it is fine.", "reader"),
            conversation(4, "@sedosaur it is fine.", "dependabot", "Bot"),
            conversation(7, "@sedosaur it is fine.", "synnax-codex"),
            conversation(5, "Looks good to me.", "member"),
            conversation(6, "> @sedosaur review\n\nThanks.", "member"),
            agent,
        ]
        assert replies(TARGET, gh, authority(TARGET, gh)) == [member, agent]


class TestReads:
    """Tests that one post reads each record once where nothing can change it."""

    def test_should_read_the_head_and_the_base_once(self, gh: FakeGH) -> None:
        post(record(), target=TARGET, gh=gh)
        # One read of the head and the base, and one of the body before its write.
        assert gh.read(f"repos/{REPO}/pulls/7") == 2

    def test_should_read_the_comments_once_without_a_finding(self, gh: FakeGH) -> None:
        post(record(), target=TARGET, gh=gh)
        assert gh.read(f"repos/{REPO}/issues/7/comments") == 1

    def test_should_take_the_comments_a_caller_read(self, gh: FakeGH) -> None:
        """Should give the same answers from comments read once, as the review does."""
        gh.comments = [conversation(1, "@sedosaur `b.go:3` checks it.", "member")]
        can = authority(TARGET, gh)
        said = comments(TARGET, gh)
        assert replies(TARGET, gh, can, said=said) == replies(TARGET, gh, can)
        assert outside_findings(TARGET, gh, said=said) == outside_findings(TARGET, gh)
        assert dismissals(TARGET, gh, [], can, said=said) == dismissals(
            TARGET, gh, [], can
        )
        assert gh.read(f"repos/{REPO}/issues/7/comments") == 4


class TestGH:
    """Tests the helper that runs the `gh` executable."""

    def test_should_show_the_error_of_a_failed_call(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capfd: pytest.CaptureFixture[str],
    ) -> None:
        gh = "#!/bin/sh\necho 'HTTP 422: Unprocessable Entity' >&2\nexit 1\n"
        monkeypatch.setenv("PATH", stub_env(write_stubs(tmp_path, {"gh": gh}))["PATH"])
        with pytest.raises(subprocess.CalledProcessError):
            call_gh("api", "-X", "POST", f"repos/{REPO}/pulls/7/reviews")
        assert "HTTP 422: Unprocessable Entity" in capfd.readouterr().err

    def test_should_show_the_body_of_a_failed_create(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capfd: pytest.CaptureFixture[str],
    ) -> None:
        gh = '#!/bin/sh\necho \'{"message": "Line invalid"}\'\nexit 1\n'
        monkeypatch.setenv("PATH", stub_env(write_stubs(tmp_path, {"gh": gh}))["PATH"])
        with pytest.raises(subprocess.CalledProcessError):
            call_gh("api", "-X", "POST", f"repos/{REPO}/pulls/7/reviews")
        assert "Line invalid" in capfd.readouterr().err

    @pytest.fixture
    def fake(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Executable:
        fake = Executable(tmp_path)
        fake.serve("api *", {"ok": 1})
        monkeypatch.setenv("PATH", stub_env(fake.bin_dir)["PATH"])
        monkeypatch.setenv("GH_API_RETRY_DELAY", "0")
        return fake

    @pytest.mark.parametrize(
        "args",
        [
            ("api", "-X", "PATCH", f"repos/{REPO}/check-runs/55", "--input", "-"),
            ("api", f"repos/{REPO}/pulls/7", "--jq", ".body"),
            ("api", "graphql", "-f", "query=query { viewer { login } }"),
        ],
    )
    def test_should_retry_a_transient_failure_of_a_repeatable_call(
        self, fake: Executable, args: tuple[str, ...]
    ) -> None:
        fake.fail("api *", "unexpected end of JSON input")
        assert call_gh(*args, stdin="{}") != ""
        assert len(fake.calls()) == 2

    def test_should_send_the_body_again_on_a_retry(self, fake: Executable) -> None:
        fake.fail("api *", "unexpected end of JSON input")
        body = '{"status": "completed"}'
        path = f"repos/{REPO}/check-runs/55"
        call_gh("api", "-X", "PATCH", path, "--input", "-", stdin=body)
        assert fake.inputs() == [body, body]

    def test_should_fail_a_client_error_at_once(self, fake: Executable) -> None:
        fake.fail("api *", "gh: Not Found (HTTP 404)")
        with pytest.raises(subprocess.CalledProcessError):
            call_gh("api", "-X", "PATCH", f"repos/{REPO}/check-runs/55")
        assert len(fake.calls()) == 1

    def test_should_fail_when_every_attempt_fails(self, fake: Executable) -> None:
        fake.fail("api *", "gh: Server Error (HTTP 502)", times=5)
        with pytest.raises(subprocess.CalledProcessError):
            call_gh("api", "-X", "PATCH", f"repos/{REPO}/check-runs/55")
        assert len(fake.calls()) == 5

    @pytest.mark.parametrize(
        "args",
        [
            ("api", "-X", "POST", f"repos/{REPO}/pulls/7/reviews", "--input", "-"),
            ("api", f"repos/{REPO}/issues/7/comments", "-f", "body=x"),
            ("api", "graphql", "-f", "query=mutation { x }"),
        ],
    )
    def test_should_send_a_create_only_once(
        self, fake: Executable, args: tuple[str, ...]
    ) -> None:
        fake.fail("api *", "unexpected end of JSON input")
        with pytest.raises(subprocess.CalledProcessError):
            call_gh(*args, stdin="{}")
        assert len(fake.calls()) == 1
