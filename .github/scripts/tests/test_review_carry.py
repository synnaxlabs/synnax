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
from pathlib import Path
from typing import Any

import pytest
import yaml

from review import Target, carry, render
from review.__main__ import main

REPO = "synnaxlabs/synnax"
OLD = "a" * 40
HEAD = "b" * 40
KEY = "7:main"
TARGET = Target(
    repo=REPO,
    pr=7,
    head=HEAD,
    base="base",
    check_run=55,
    run_url="https://github.com/synnaxlabs/synnax/actions/runs/2",
    bot="sedosaur",
)
PATCH = "@@ -1,3 +1,4 @@ func f() {\n one\n-two\n+two\n+three\n four"


def lines(items: list[dict[str, Any]]) -> str:
    return "".join(json.dumps(i) + "\n" for i in items)


def summary_edit(commit: str) -> dict[str, Any]:
    block = f"[c](https://github.com/{REPO}/commit/{commit})"
    body = f"Fixes A.\n<!-- sedosaur_comment -->\n{block}\n<!-- /sedosaur_comment -->"
    return {"editor": {"__typename": "Bot", "login": "sedosaur"}, "diff": body}


def check_run(**kw: Any) -> dict[str, Any]:
    run: dict[str, Any] = {
        "app": {"slug": "sedosaur"},
        "external_id": KEY,
        "started_at": "2026-11-08T05:00:00Z",
        "conclusion": "success",
        "output": {
            "title": "Confidence Score: 4/5",
            "summary": "Fix one thing.\n\nFindings: 1 P1.",
            "text": render.RULES,
        },
    }
    return run | kw


def file(**kw: Any) -> dict[str, Any]:
    base = {"filename": "a.go", "status": "modified", "sha": "blob", "patch": PATCH}
    return base | kw


def thread(*replies: dict[str, Any]) -> dict[str, Any]:
    first = {
        "databaseId": 1,
        "author": {"__typename": "Bot", "login": "sedosaur"},
        "body": "<picture></picture> **Samples**\n\nText.",
    }
    return {
        "id": "T1",
        "path": "a.go",
        "resolved": False,
        "comments": [first, *replies],
    }


DISMISSAL = {
    "databaseId": 2,
    "author": {"__typename": "User", "login": "someone"},
    "body": "@sedosaur dismiss",
}


PASSED = check_run()["output"] | {"title": "Confidence Score: 5/5"}


class FakeGH:
    """Serves pull request 7, whose bot reviewed OLD, and records each write. A write
    to check run 55 makes it the newest run of HEAD."""

    def __init__(self) -> None:
        self.edits = [summary_edit(OLD)]
        self.body: str = self.edits[0]["diff"]
        self.threads: list[dict[str, Any]] = []
        self.runs = {OLD: [check_run()], HEAD: []}
        self.files = {OLD: [file()], HEAD: [file()]}
        self.writes: list[tuple[str, str, dict[str, Any]]] = []

    def __call__(self, *args: str, stdin: str | None = None) -> str:
        if args[:2] == ("api", "-X"):
            assert stdin is not None
            payload = json.loads(stdin)
            self.writes.append((args[2], args[3], payload))
            if args[3] == f"repos/{REPO}/check-runs/55":
                output = {"text": None} | payload["output"]
                late = "2026-11-08T07:00:00Z"
                self.runs[HEAD].append(
                    check_run(name="Sedosaur Review", started_at=late, output=output)
                )
            return ""
        path = args[2] if args[1] == "--paginate" else args[1]
        if path == "graphql":
            if any("reviewThreads" in a for a in args):
                return lines(self.threads)
            return lines(self.edits)
        if path == f"repos/{REPO}/pulls/7":
            return self.body + "\n"
        if path == f"repos/{REPO}/check-runs/55":
            return KEY + "\n"
        if path == f"repos/{REPO}/issues/7/comments":
            return ""
        if path == f"repos/{REPO}/collaborators/someone/permission":
            return "write\n"
        for commit, runs in self.runs.items():
            if path.startswith(f"repos/{REPO}/commits/{commit}/check-runs?"):
                return lines(runs)
        for commit, files in self.files.items():
            if path == f"repos/{REPO}/compare/base...{commit}":
                return lines(files)
        raise AssertionError(f"unexpected gh call: {args}")


@pytest.fixture
def gh() -> FakeGH:
    return FakeGH()


class TestCarry:
    """Tests giving a head the newest review when its diff did not change."""

    def test_should_give_the_head_the_review_of_the_same_diff(self, gh: FakeGH) -> None:
        assert carry(TARGET, gh, key=KEY)
        [done] = gh.writes
        assert done[:2] == ("PATCH", f"repos/{REPO}/check-runs/55")
        assert done[2]["status"] == "completed"
        assert done[2]["conclusion"] == "success"
        output = done[2]["output"]
        assert output["title"] == "Confidence Score: 4/5"
        assert output["summary"] == (
            f"The diff is the same as at [aaaaaaa](https://github.com/{REPO}/commit/"
            f"{OLD}), so this is its review.\n\nFix one thing.\n\nFindings: 1 P1."
        )
        assert output["text"] == render.RULES

    def test_should_not_carry_a_review_under_older_rules(self, gh: FakeGH) -> None:
        listing = render.listing([])
        gh.runs[OLD] = [check_run(output=check_run()["output"] | {"text": listing})]
        assert not carry(TARGET, gh, key=KEY)
        assert gh.writes == []

    def test_should_score_the_head_5_when_its_findings_are_dismissed(
        self, gh: FakeGH
    ) -> None:
        listing = render.RULES + render.LISTING_START + '[["a.go", "Samples"]]'
        listing += render.LISTING_END
        gh.runs[OLD] = [check_run(output=check_run()["output"] | {"text": listing})]
        gh.threads = [thread(DISMISSAL)]
        assert carry(TARGET, gh, key=KEY)
        [carried, scored, edit] = gh.writes
        assert carried[2]["output"]["title"] == "Confidence Score: 4/5"
        assert scored[:2] == ("POST", f"repos/{REPO}/check-runs")
        assert scored[2]["head_sha"] == HEAD
        assert scored[2]["external_id"] == KEY
        assert scored[2]["output"]["title"] == "Confidence Score: 5/5"
        assert f"<!-- sedosaur_passed:{HEAD} -->" in edit[2]["body"]

    def test_should_edit_the_body_after_it_carries_a_5(self, gh: FakeGH) -> None:
        gh.runs[OLD] = [check_run(output=PASSED)]
        gh.body = gh.body.replace("Fixes A.", "Fixes B.")
        assert carry(TARGET, gh, key=KEY)
        [done, edit] = gh.writes
        assert done[2]["output"]["title"] == "Confidence Score: 5/5"
        assert edit[:2] == ("PATCH", f"repos/{REPO}/pulls/7")
        assert edit[2]["body"] == (
            f"Fixes B.\n<!-- sedosaur_comment -->\n[c](https://github.com/{REPO}/commit/"
            f"{OLD})\n<!-- sedosaur_passed:{HEAD} -->\n<!-- /sedosaur_comment -->"
        )

    def test_should_let_the_workflow_edit_the_body(self) -> None:
        root = Path(__file__).resolve().parents[2]
        text = (root / "workflows" / "review.sedosaur.yaml").read_text()
        steps = yaml.safe_load(text)["jobs"]["start"]["steps"]
        [app] = [s for s in steps if s.get("id") == "app"]
        assert app["with"]["permission-pull-requests"] == "write"

    def test_should_replace_the_mark_of_an_older_head(self, gh: FakeGH) -> None:
        gh.runs[OLD] = [check_run(output=PASSED)]
        end = "<!-- /sedosaur_comment -->"
        old = gh.body.replace(end, f"<!-- sedosaur_passed:{'c' * 40} -->\n{end}")
        gh.body = gh.edits[0]["diff"] = old
        assert carry(TARGET, gh, key=KEY)
        body = gh.writes[-1][2]["body"]
        assert body.count("sedosaur_passed") == 1
        assert f"sedosaur_passed:{HEAD}" in body

    def test_should_put_the_newest_summary_in_the_body(self, gh: FakeGH) -> None:
        gh.runs[OLD] = [check_run(output=PASSED)]
        gh.body = summary_edit("c" * 40)["diff"]
        assert carry(TARGET, gh, key=KEY)
        body = gh.writes[-1][2]["body"]
        assert OLD in body
        assert "c" * 40 not in body

    def test_should_keep_the_review_when_the_body_cannot_be_edited(
        self, gh: FakeGH, capsys: pytest.CaptureFixture[str]
    ) -> None:
        gh.runs[OLD] = [check_run(output=PASSED)]

        def fail(*args: str, stdin: str | None = None) -> str:
            if f"repos/{REPO}/pulls/7" in args:
                raise subprocess.CalledProcessError(1, "gh")
            return gh(*args, stdin=stdin)

        assert carry(TARGET, fail, key=KEY)
        out, err = capsys.readouterr()
        assert out == ""
        assert err.startswith("::warning::Could not announce the score")
        [done] = gh.writes
        assert done[2]["output"]["title"] == "Confidence Score: 5/5"

    def test_should_keep_the_review_when_dismissals_cannot_be_read(
        self, gh: FakeGH, capsys: pytest.CaptureFixture[str]
    ) -> None:
        def fail(*args: str, stdin: str | None = None) -> str:
            if any("reviewThreads" in a for a in args):
                raise subprocess.CalledProcessError(1, "gh")
            return gh(*args, stdin=stdin)

        assert carry(TARGET, fail, key=KEY)
        out, err = capsys.readouterr()
        assert out == ""
        assert err.startswith("::warning::Could not read dismissals")
        [done] = gh.writes
        assert done[2]["output"]["title"] == "Confidence Score: 4/5"

    def test_should_carry_a_diff_whose_lines_moved(self, gh: FakeGH) -> None:
        moved = PATCH.replace("@@ -1,3 +1,4 @@", "@@ -11,3 +12,4 @@")
        gh.files[HEAD] = [file(patch=moved, sha="other")]
        assert carry(TARGET, gh, key=KEY)

    def test_should_take_the_newest_run_of_the_commit(self, gh: FakeGH) -> None:
        late = check_run(started_at="2026-11-08T06:00:00Z", conclusion="failure")
        gh.runs[OLD] = [check_run(), late]
        assert not carry(TARGET, gh, key=KEY)
        assert gh.writes == []

    @pytest.mark.parametrize(
        "changed",
        [
            [file(patch=PATCH + "\n+five")],
            [file(), file(filename="b.go")],
            [file(status="renamed", previous_filename="old.go")],
        ],
    )
    def test_should_not_carry_a_changed_diff(
        self, gh: FakeGH, changed: list[dict[str, Any]]
    ) -> None:
        gh.files[HEAD] = changed
        assert not carry(TARGET, gh, key=KEY)
        assert gh.writes == []

    def test_should_not_carry_a_file_without_a_patch(self, gh: FakeGH) -> None:
        gh.files = {OLD: [file(patch=None)], HEAD: [file(patch=None)]}
        assert not carry(TARGET, gh, key=KEY)

    def test_should_not_carry_a_comparison_it_cannot_list(self, gh: FakeGH) -> None:
        many = [file(filename=f"{i}.go") for i in range(300)]
        gh.files = {OLD: many, HEAD: many}
        assert not carry(TARGET, gh, key=KEY)

    @pytest.mark.parametrize(
        "runs",
        [
            [],
            [check_run(conclusion="failure")],
            [check_run(external_id="7:release/1.0")],
            [check_run(app={"slug": "greptile"})],
        ],
    )
    def test_should_not_carry_without_a_review_that_succeeded(
        self, gh: FakeGH, runs: list[dict[str, Any]]
    ) -> None:
        gh.runs[OLD] = runs
        assert not carry(TARGET, gh, key=KEY)
        assert gh.writes == []

    def test_should_not_carry_when_the_bot_reviewed_nothing(self, gh: FakeGH) -> None:
        gh.edits = []
        assert not carry(TARGET, gh, key=KEY)

    def test_should_not_carry_the_review_of_the_head_itself(self, gh: FakeGH) -> None:
        gh.edits = [summary_edit(HEAD)]
        assert not carry(TARGET, gh, key=KEY)


class TestCommand:
    """Tests the `carry` command of the review CLI."""

    @pytest.fixture(autouse=True)
    def env(self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setattr("review.__main__.gh", gh)
        env = {
            "GITHUB_REPOSITORY": REPO,
            "PR": "7",
            "HEAD_SHA": HEAD,
            "BASE_SHA": "base",
            "CHECK_RUN": "55",
            "RUN_URL": TARGET.run_url,
            "BOT": "sedosaur",
            "KEY": KEY,
        }
        for k, v in env.items():
            monkeypatch.setenv(k, v)

    def test_should_print_true_when_it_carries(
        self, gh: FakeGH, capsys: pytest.CaptureFixture[str]
    ) -> None:
        main(["carry"])
        assert capsys.readouterr().out == "true\n"
        assert [w[:2] for w in gh.writes] == [("PATCH", f"repos/{REPO}/check-runs/55")]

    def test_should_print_false_when_it_does_not(
        self, gh: FakeGH, capsys: pytest.CaptureFixture[str]
    ) -> None:
        gh.edits = []
        main(["carry"])
        assert capsys.readouterr().out == "false\n"

    @pytest.mark.parametrize(
        "argv", [[], ["carry", "review.json"], ["run"], ["review", "review.json"]]
    )
    def test_should_exit_with_the_usage_on_wrong_arguments(
        self, argv: list[str]
    ) -> None:
        with pytest.raises(SystemExit) as raised:
            main(argv)
        assert str(raised.value.code).startswith("Reviews a pull request")
