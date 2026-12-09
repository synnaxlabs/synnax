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

import pytest
from scripts_common import FakeGH

AGENT = Path(__file__).resolve().parents[1] / "agent"
THREAD = "PRRT_kwDOabc-1"


def env(gh: FakeGH) -> dict[str, str]:
    return {
        **os.environ,
        "PATH": f"{gh.bin_dir}:{os.environ['PATH']}",
        "GIT_CONFIG_GLOBAL": os.devnull,
        "GIT_CONFIG_NOSYSTEM": "1",
        "GIT_AUTHOR_NAME": "Agent",
        "GIT_AUTHOR_EMAIL": "agent@example.com",
        "GIT_COMMITTER_NAME": "Agent",
        "GIT_COMMITTER_EMAIL": "agent@example.com",
    }


class Repo:
    """A bare origin, the agent's clone on branch `feature`, and a second clone that
    stands in for the owner. `git-sync-pr` sees PR 7 with head `feature` and base
    `main`."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = env(self.gh)
        self.origin = path / "origin.git"
        self.work = path / "work"
        self.owner = path / "owner"
        self.git(path, "init", "-q", "--bare", "-b", "main", str(self.origin))
        self.git(path, "clone", "-q", str(self.origin), str(self.work))
        self.commit(self.work, "a.txt", "a\n")
        self.git(self.work, "push", "-q", "origin", "HEAD:main")
        self.git(self.work, "switch", "-q", "-c", "feature")
        self.commit(self.work, "b.txt", "b\n")
        self.git(self.work, "push", "-q", "origin", "feature")
        self.git(path, "clone", "-q", str(self.origin), str(self.owner))
        self.pr(head="feature", base="main")

    def pr(self, *, head: str, base: str, cross: bool = False) -> None:
        self.gh.serve(
            "pr view",
            {"headRefName": head, "baseRefName": base, "isCrossRepository": cross},
        )

    def git(self, cwd: Path, *args: str) -> str:
        return subprocess.run(
            ["git", *args],
            cwd=cwd,
            env=self.env,
            capture_output=True,
            text=True,
            check=True,
        ).stdout.strip()

    def commit(self, cwd: Path, name: str, text: str) -> None:
        (cwd / name).write_text(text)
        self.git(cwd, "add", name)
        self.git(cwd, "commit", "-q", "-m", name)

    def owner_push(self, branch: str, name: str, text: str) -> None:
        self.git(self.owner, "fetch", "-q", "origin")
        self.git(self.owner, "switch", "-q", "-C", branch, f"origin/{branch}")
        self.commit(self.owner, name, text)
        self.git(self.owner, "push", "-q", "origin", branch)

    def remote(self, branch: str) -> str:
        return self.git(self.origin, "rev-parse", branch)

    def sync(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(AGENT / "git-sync-pr"), *args],
            cwd=self.work,
            env=self.env,
            capture_output=True,
            text=True,
        )


@pytest.fixture
def repo(tmp_path: Path) -> Repo:
    return Repo(tmp_path)


class TestGitSyncPR:
    """Tests for `git-sync-pr`."""

    @pytest.mark.parametrize("args", [[], ["abc"], ["7", "8"]])
    def test_should_reject_bad_input(self, repo: Repo, args: list[str]) -> None:
        assert repo.sync(*args).returncode == 2
        assert repo.gh.calls() == []

    def test_should_merge_base_and_owner_pushes_then_push(self, repo: Repo) -> None:
        repo.owner_push("main", "m.txt", "m\n")
        repo.owner_push("feature", "o.txt", "o\n")
        owner_head = repo.remote("feature")
        repo.commit(repo.work, "c.txt", "c\n")
        result = repo.sync("7")
        assert result.returncode == 0, result.stderr
        head = repo.git(repo.work, "rev-parse", "HEAD")
        assert result.stdout.strip() == f"Pushed feature at {head}"
        assert repo.remote("feature") == head
        for ancestor in [owner_head, repo.remote("main")]:
            repo.git(repo.work, "merge-base", "--is-ancestor", ancestor, head)
        assert (repo.work / "m.txt").exists()
        assert (repo.work / "o.txt").exists()

    def test_should_never_merge_the_parent_into_a_stacked_child(
        self, repo: Repo
    ) -> None:
        repo.git(repo.work, "switch", "-q", "-c", "child")
        repo.commit(repo.work, "child.txt", "child\n")
        repo.git(repo.work, "push", "-q", "origin", "child")
        repo.owner_push("child", "c.txt", "c\n")
        repo.owner_push("feature", "p.txt", "p\n")
        repo.owner_push("main", "m.txt", "m\n")
        repo.pr(head="child", base="feature")
        result = repo.sync("7")
        assert result.returncode == 0, result.stderr
        assert "Only the stack's owner restacks" in result.stderr
        assert (repo.work / "c.txt").exists()
        assert not (repo.work / "p.txt").exists()
        assert not (repo.work / "m.txt").exists()

    def test_should_merge_a_release_base(self, repo: Repo) -> None:
        repo.git(repo.work, "push", "-q", "origin", "main:release/1.0")
        repo.owner_push("release/1.0", "r.txt", "r\n")
        repo.pr(head="feature", base="release/1.0")
        result = repo.sync("7")
        assert result.returncode == 0, result.stderr
        assert (repo.work / "r.txt").exists()

    def test_should_refuse_the_wrong_branch(self, repo: Repo) -> None:
        repo.git(repo.work, "switch", "-q", "main")
        result = repo.sync("7")
        assert result.returncode == 1
        assert "git switch feature" in result.stderr

    def test_should_refuse_uncommitted_changes(self, repo: Repo) -> None:
        (repo.work / "b.txt").write_text("dirty\n")
        before = repo.remote("feature")
        result = repo.sync("7")
        assert result.returncode == 1
        assert "not committed" in result.stderr
        assert repo.remote("feature") == before

    def test_should_refuse_a_fork(self, repo: Repo) -> None:
        repo.pr(head="feature", base="main", cross=True)
        result = repo.sync("7")
        assert result.returncode == 1
        assert "fork" in result.stderr

    def test_should_stop_on_conflict_and_push_nothing(self, repo: Repo) -> None:
        repo.owner_push("feature", "b.txt", "owner\n")
        before = repo.remote("feature")
        repo.commit(repo.work, "b.txt", "agent\n")
        result = repo.sync("7")
        assert result.returncode == 1
        assert "conflicts" in result.stderr
        assert repo.remote("feature") == before

    def rewrite_feature(self, repo: Repo, *, same_patch: bool = False) -> str:
        """Force-pushes `feature` as the owner's restack does: onto a new `main`,
        with a copy of the agent's pushed commit or with other work."""
        repo.owner_push("main", "m.txt", "m\n")
        repo.git(repo.owner, "switch", "-q", "-C", "feature", "origin/main")
        if same_patch:
            repo.commit(repo.owner, "b.txt", "b\n")
        else:
            repo.commit(repo.owner, "x.txt", "x\n")
        repo.git(repo.owner, "push", "-q", "--force", "origin", "feature")
        return repo.remote("feature")

    def assert_refused(self, repo: Repo, rewritten: str) -> None:
        result = repo.sync("7")
        assert result.returncode == 1
        assert "was force-pushed" in result.stderr
        assert repo.remote("feature") == rewritten
        assert not (repo.work / "x.txt").exists()

    def test_should_refuse_a_force_pushed_head_on_every_run(self, repo: Repo) -> None:
        rewritten = self.rewrite_feature(repo)
        repo.commit(repo.work, "c.txt", "c\n")
        self.assert_refused(repo, rewritten)
        self.assert_refused(repo, rewritten)

    def test_should_refuse_after_another_fetch_moved_the_ref(self, repo: Repo) -> None:
        rewritten = self.rewrite_feature(repo)
        repo.git(repo.work, "fetch", "-q", "origin")
        self.assert_refused(repo, rewritten)

    def test_should_refuse_a_rebased_copy_without_a_tracking_ref(
        self, repo: Repo
    ) -> None:
        rewritten = self.rewrite_feature(repo, same_patch=True)
        repo.git(repo.work, "update-ref", "-d", "refs/remotes/origin/feature")
        self.assert_refused(repo, rewritten)

    def test_should_accept_a_cherry_pick_that_the_remote_merged_in(
        self, repo: Repo
    ) -> None:
        repo.owner_push("main", "fix.txt", "fix\n")
        repo.git(repo.work, "fetch", "-q", "origin")
        repo.git(repo.work, "cherry-pick", "origin/main")
        repo.git(repo.owner, "switch", "-q", "-C", "feature", "origin/feature")
        repo.git(repo.owner, "merge", "-q", "--no-edit", "origin/main")
        repo.git(repo.owner, "push", "-q", "origin", "feature")
        result = repo.sync("7")
        assert result.returncode == 0, result.stderr
        assert repo.remote("feature") == repo.git(repo.work, "rev-parse", "HEAD")

    def test_should_sync_again_once_the_branch_drops_the_old_history(
        self, repo: Repo
    ) -> None:
        rewritten = self.rewrite_feature(repo)
        self.assert_refused(repo, rewritten)
        repo.git(repo.work, "reset", "-q", "--hard", "origin/feature")
        repo.commit(repo.work, "c.txt", "c\n")
        result = repo.sync("7")
        assert result.returncode == 0, result.stderr
        assert repo.remote("feature") == repo.git(repo.work, "rev-parse", "HEAD")

    def test_should_refuse_when_the_remote_moves_after_fetch(self, repo: Repo) -> None:
        repo.owner_push("main", "m.txt", "m\n")
        hook = repo.work / ".git" / "hooks" / "post-merge"
        hook.write_text(
            "#!/bin/sh\nunset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE\n"
            f"cd {repo.owner} && git fetch -q origin"
            " && git switch -q -C feature origin/feature"
            " && echo r > r.txt && git add r.txt && git commit -qm r"
            " && git push -q origin feature\n"
        )
        hook.chmod(0o755)
        result = repo.sync("7")
        assert result.returncode == 1
        assert "Someone else pushed" in result.stderr
        assert repo.remote("feature") != repo.git(repo.work, "rev-parse", "HEAD")


class TestGHThreadReply:
    """Tests for `gh-thread-reply`."""

    def run(self, gh: FakeGH, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(AGENT / "gh-thread-reply"), *args],
            env=env(gh),
            capture_output=True,
            text=True,
        )

    @pytest.fixture
    def gh(self, tmp_path: Path) -> FakeGH:
        gh = FakeGH(tmp_path)
        gh.serve("pr view", {"id": "PR_7"})
        return gh

    @pytest.fixture
    def body(self, tmp_path: Path) -> Path:
        body = tmp_path / "body.md"
        body.write_text("Fixed in abc123. `$id` stays literal.\n")
        return body

    @pytest.mark.parametrize(
        "args", [["x", THREAD], ["x", THREAD, "f"], ["7", "PR_1", "f"]]
    )
    def test_should_reject_bad_input(self, gh: FakeGH, args: list[str]) -> None:
        assert self.run(gh, *args).returncode == 2
        assert gh.calls() == []

    def test_should_post_the_file_as_the_reply(self, gh: FakeGH, body: Path) -> None:
        gh.serve(
            "api graphql",
            {
                "data": {
                    "node": {"pullRequest": {"id": "PR_7"}},
                    "addPullRequestReviewThreadReply": {"comment": {"url": "u"}},
                }
            },
        )
        result = self.run(gh, "7", THREAD, str(body))
        assert result.returncode == 0, result.stderr
        assert result.stdout.strip() == "u"
        reply = gh.calls()[-1]
        assert f"body=@{body}" in reply
        assert f"id={THREAD}" in reply

    def test_should_refuse_a_thread_on_another_pr(self, gh: FakeGH, body: Path) -> None:
        gh.serve("api graphql", {"data": {"node": {"pullRequest": {"id": "PR_8"}}}})
        result = self.run(gh, "7", THREAD, str(body))
        assert result.returncode == 1
        assert "not on PR #7" in result.stderr
        assert len(gh.calls()) == 2


class TestGHThreadResolve:
    """Tests for `gh-thread-resolve`."""

    def run(self, gh: FakeGH, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(AGENT / "gh-thread-resolve"), *args],
            env=env(gh),
            capture_output=True,
            text=True,
        )

    @pytest.mark.parametrize(("resolved", "code"), [(True, 0), (False, 1)])
    def test_should_report_the_result(
        self, tmp_path: Path, resolved: bool, code: int
    ) -> None:
        gh = FakeGH(tmp_path)
        gh.serve(
            "api graphql",
            {"data": {"resolveReviewThread": {"thread": {"isResolved": resolved}}}},
        )
        assert self.run(gh, THREAD).returncode == code
        assert f"id={THREAD}" in gh.calls()[0]

    def test_should_reject_a_bad_id(self, tmp_path: Path) -> None:
        gh = FakeGH(tmp_path)
        assert self.run(gh, "1; rm -rf /").returncode == 2
        assert gh.calls() == []
