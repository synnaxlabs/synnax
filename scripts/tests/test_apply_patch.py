#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path

import pytest
from scripts_common import git, write_stubs

from agent.agent import encrypt, main as deliver
from agent.apply_patch import main

FAKE_GH = """#!/usr/bin/env python3
import json, os, shutil, sys
args = sys.argv[1:]
with open(os.environ["FAKE_CALLS"], "a") as f:
    f.write(json.dumps(args) + "\\n")
artifacts = os.environ["FAKE_ARTIFACTS"]
if args[:3] == ["api", "--include", "user"]:
    print("HTTP/2.0 200 OK")
    if os.environ["FAKE_SCOPES"] != "none":
        print("X-Oauth-Scopes: " + os.environ["FAKE_SCOPES"])
    print()
    print("{}")
elif args[:2] == ["run", "download"]:
    into = args[args.index("--dir") + 1]
    if "--name" in args:
        name = args[args.index("--name") + 1]
        shutil.copytree(os.path.join(artifacts, name), into, dirs_exist_ok=True)
    else:
        for name in os.listdir(artifacts):
            shutil.copytree(os.path.join(artifacts, name), os.path.join(into, name))
elif args[:2] == ["pr", "view"]:
    print(os.environ["FAKE_PR_BRANCH"] + " false")
elif args[:2] == ["pr", "create"]:
    print("https://github.com/synnaxlabs/synnax/pull/1")
elif args[:2] in (["pr", "checkout"], ["pr", "comment"]):
    pass
else:
    sys.exit("unexpected gh call: " + " ".join(args))
"""

IDENTITY = ("-c", "user.name=t", "-c", "user.email=t@t")
TEMPLATE = "## Description\n\n## Performance\n\n## Review tier\n"
# Enough lines that git finds a move of the file.
LONG = "".join(f"line {n}\n" for n in range(20))


@dataclass
class Setup:
    checkout: Path
    origin: Path
    artifact: Path
    start: str

    def save(self, *, patch: str, branch: str, key: Path, check_run: int = 5) -> None:
        held = [".github/workflows/ci.yaml"]
        info = {"branch": branch, "pr": None, "start": self.start, "held": held}
        artifact = self.artifact / f"agent-change-{check_run}"
        artifact.mkdir(parents=True)
        (artifact / "change.json").write_text(json.dumps(info))
        (artifact / "change.patch.asc").write_text(encrypt(patch, recipient=key))


@pytest.fixture
def gpg_home() -> Iterator[tuple[Path, Path]]:
    """A GPG home with one key pair, and its public key file."""
    # A short home, since the gpg-agent socket path has a length limit.
    home = Path(tempfile.mkdtemp(dir="/tmp"))
    gpg = ["gpg", "--homedir", str(home), "--batch", "--passphrase", ""]
    generate = [*gpg, "--quick-gen-key", "Key <k@example.com>", "default", "default"]
    subprocess.run([*generate, "never"], check=True, capture_output=True)
    key = home / "key.asc"
    key.write_text(subprocess.check_output([*gpg, "--armor", "--export"], text=True))
    yield home, key
    subprocess.run(["gpgconf", "--homedir", str(home), "--kill", "all"])
    shutil.rmtree(home, ignore_errors=True)


@pytest.fixture
def setup(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, gpg_home: tuple[Path, Path]
) -> Setup:
    """A checkout of a bare origin with one commit on main, as the working directory,
    with a fake gh that has the workflow scope and the artifact of run 9."""
    origin = tmp_path / "origin.git"
    git(tmp_path, "init", "--quiet", "--bare", "--initial-branch", "main", str(origin))
    checkout = tmp_path / "checkout"
    git(tmp_path, "clone", "--quiet", str(origin), str(checkout))
    (checkout / "README.md").write_text("readme\n")
    (checkout / ".github").mkdir()
    (checkout / ".github/pull_request_template.md").write_text(TEMPLATE)
    (checkout / ".github/workflows").mkdir()
    (checkout / ".github/workflows/old.yaml").write_text(LONG)
    (checkout / "scripts").mkdir()
    (checkout / "scripts/x.sh").write_text(LONG.replace("line", "step"))
    git(checkout, "add", "--all")
    git(checkout, *IDENTITY, "commit", "-qm", "start")
    git(checkout, "push", "--quiet", "origin", "HEAD:refs/heads/main")
    bin_dir = write_stubs(tmp_path / "bin", {"gh": FAKE_GH})
    artifact = tmp_path / "artifacts"
    artifact.mkdir()
    monkeypatch.setenv(
        "PATH", f"{bin_dir}:/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin"
    )
    monkeypatch.setenv("FAKE_SCOPES", "repo, workflow")
    monkeypatch.setenv("FAKE_ARTIFACTS", str(artifact))
    monkeypatch.setenv("FAKE_CALLS", str(tmp_path / "calls"))
    monkeypatch.setenv("GNUPGHOME", str(gpg_home[0]))
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", str(tmp_path / "gitconfig"))
    monkeypatch.setenv("GIT_AUTHOR_NAME", "A Maintainer")
    monkeypatch.setenv("GIT_AUTHOR_EMAIL", "m@example.com")
    monkeypatch.setenv("GIT_COMMITTER_NAME", "A Maintainer")
    monkeypatch.setenv("GIT_COMMITTER_EMAIL", "m@example.com")
    monkeypatch.chdir(checkout)
    start = git(checkout, "rev-parse", "HEAD")
    return Setup(checkout=checkout, origin=origin, artifact=artifact, start=start)


def make_patch(setup: Setup, tmp_path: Path) -> str:
    """Returns the patch of a change to fixed.txt and a workflow, made on start."""
    work = tmp_path / "work"
    git(tmp_path, "clone", "--quiet", str(setup.origin), str(work))
    (work / "fixed.txt").write_text("fixed\n")
    (work / ".github/workflows/ci.yaml").write_text("on: push\n")
    git(work, "add", "--all")
    git(work, *IDENTITY, "commit", "-qm", "change")
    return subprocess.check_output(
        ["git", "diff", "--binary", setup.start, "HEAD"], cwd=work, text=True
    )


def branches(origin: Path) -> list[str]:
    out = git(origin, "for-each-ref", "--format=%(refname:short)", "refs/heads")
    return out.splitlines()


@pytest.mark.skipif(shutil.which("gpg") is None, reason="needs gpg")
@pytest.mark.skipif(sys.platform == "win32", reason="fake gh is a script")
class TestApplyPatch:
    @pytest.mark.parametrize("scopes", ["repo, read:org", "none"])
    def test_should_refuse_a_login_without_the_workflow_scope(
        self,
        setup: Setup,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_home: tuple[Path, Path],
        scopes: str,
    ) -> None:
        setup.save(patch=make_patch(setup, tmp_path), branch="", key=gpg_home[1])
        monkeypatch.setenv("FAKE_SCOPES", scopes)
        with pytest.raises(SystemExit, match="workflow scope"):
            main(["9", "--yes"])
        assert branches(setup.origin) == ["main"]

    def test_should_push_the_whole_change_to_a_new_branch_without_a_pr(
        self, setup: Setup, tmp_path: Path, gpg_home: tuple[Path, Path]
    ) -> None:
        setup.save(patch=make_patch(setup, tmp_path), branch="", key=gpg_home[1])
        assert main(["9"], ask=lambda _: "y") == 0
        assert branches(setup.origin) == ["agent/held-9", "main"]
        tree = git(setup.origin, "ls-tree", "-r", "--name-only", "agent/held-9")
        assert {"fixed.txt", ".github/workflows/ci.yaml"} <= set(tree.splitlines())
        parent = git(setup.origin, "rev-parse", "agent/held-9~1")
        assert parent == setup.start

    def test_should_push_only_the_held_files_on_top_of_the_pushed_branch(
        self, setup: Setup, tmp_path: Path, gpg_home: tuple[Path, Path]
    ) -> None:
        patch = make_patch(setup, tmp_path)
        branch = "agent/claude/fix-1"
        (setup.checkout / "fixed.txt").write_text("fixed\n")
        git(setup.checkout, "add", "--all")
        git(setup.checkout, *IDENTITY, "commit", "-qm", "rest")
        pushed = git(setup.checkout, "rev-parse", "HEAD")
        git(setup.checkout, "push", "--quiet", "origin", f"HEAD:refs/heads/{branch}")
        setup.save(patch=patch, branch=branch, key=gpg_home[1])
        assert main(["9", "--yes"]) == 0
        assert git(setup.origin, "rev-parse", f"{branch}~1") == pushed
        changed = git(setup.origin, "show", "--name-only", "--format=", branch)
        assert changed == ".github/workflows/ci.yaml"
        author = git(setup.origin, "log", "-1", "--format=%an", branch)
        assert author == "A Maintainer"

    def test_should_push_nothing_without_a_yes(
        self, setup: Setup, tmp_path: Path, gpg_home: tuple[Path, Path]
    ) -> None:
        setup.save(patch=make_patch(setup, tmp_path), branch="", key=gpg_home[1])
        assert main(["9"], ask=lambda _: "n") == 1
        assert branches(setup.origin) == ["main"]
        assert git(setup.checkout, "worktree", "list").count("\n") == 0

    def test_should_pick_the_artifact_that_the_check_run_names(
        self, setup: Setup, tmp_path: Path, gpg_home: tuple[Path, Path]
    ) -> None:
        patch = make_patch(setup, tmp_path)
        setup.save(patch=patch, branch="", key=gpg_home[1], check_run=1)
        setup.save(patch=patch, branch="", key=gpg_home[1], check_run=2)
        with pytest.raises(SystemExit, match="2 change artifacts"):
            main(["9", "--yes"])
        assert branches(setup.origin) == ["main"]
        assert main(["9", "2", "--yes"]) == 0
        assert branches(setup.origin) == ["agent/held-9", "main"]


AGENT = """#!/bin/sh
set -e
{script}
printf '{{"type": "result", "is_error": false, "result": "Done."}}\\n'
"""

MOVES = (
    "git mv .github/workflows/old.yaml docs-old.yaml\n"
    "git mv scripts/x.sh .github/workflows/x.yaml"
)
MIXED = "echo fixed > fixed.txt\necho ci > .github/workflows/ci.yaml"


def tree(origin: Path, branch: str) -> set[str]:
    out = git(origin, "ls-tree", "-r", "--name-only", branch)
    return set(out.splitlines())


@pytest.mark.skipif(shutil.which("gpg") is None, reason="needs gpg")
@pytest.mark.skipif(sys.platform == "win32", reason="fake gh is a script")
class TestDeliverThenApply:
    """Runs the wrapper on a change, then applies what it held back."""

    def deliver(
        self,
        setup: Setup,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        key: Path,
        script: str,
        *flags: str,
    ) -> dict[str, object]:
        agent = write_stubs(tmp_path, {"agent": AGENT.format(script=script)}) / "agent"
        monkeypatch.setenv("AGENT_GIT_NAME", "Agent[bot]")
        monkeypatch.setenv("AGENT_GIT_EMAIL", "1+agent@users.noreply.github.com")
        monkeypatch.setenv("BLOB_READ_WRITE_TOKEN", "token")
        monkeypatch.setenv("GITHUB_RUN_ID", "77")
        monkeypatch.setenv("CHECK_RUN_ID", "5")
        monkeypatch.setenv("GITHUB_REPOSITORY", "synnaxlabs/synnax")
        monkeypatch.setenv("RUNNER_TEMP", str(tmp_path))
        monkeypatch.delenv("GITHUB_OUTPUT", raising=False)
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        change = setup.artifact / "agent-change-5"
        argv = ["--prompt", "Fix CI", "--agent", "claude", "--bin", str(agent)]
        argv += ["--patch", str(change), "--patch-key", str(key), *flags]
        assert deliver(argv) == 0
        info: dict[str, object] = json.loads((change / "change.json").read_text())
        return info

    def comments(self, tmp_path: Path) -> list[str]:
        calls = [
            json.loads(line) for line in (tmp_path / "calls").read_text().splitlines()
        ]
        return [
            Path(c[c.index("--body-file") + 1]).read_text()
            for c in calls
            if c[:2] == ["pr", "comment"]
        ]

    def test_should_push_both_sides_of_a_move_with_workflows(
        self,
        setup: Setup,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_home: tuple[Path, Path],
    ) -> None:
        info = self.deliver(setup, tmp_path, monkeypatch, gpg_home[1], MOVES)
        assert info["held"] == [
            ".github/workflows/old.yaml",
            ".github/workflows/x.yaml",
        ]
        branch = str(info["branch"])
        pushed = tree(setup.origin, branch)
        assert "docs-old.yaml" in pushed
        assert "scripts/x.sh" not in pushed
        assert ".github/workflows/old.yaml" in pushed
        assert ".github/workflows/x.yaml" not in pushed
        [note] = self.comments(tmp_path)
        assert "apply_patch.py 77 5" in note
        assert main(["77", "5", "--yes"]) == 0
        applied = tree(setup.origin, branch)
        assert ".github/workflows/old.yaml" not in applied
        assert ".github/workflows/x.yaml" in applied
        assert "scripts/x.sh" not in applied
        moved = git(setup.origin, "show", f"{branch}:.github/workflows/x.yaml")
        assert moved == LONG.replace("line", "step").strip()

    def test_should_keep_bytes_that_are_not_utf8(
        self,
        setup: Setup,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_home: tuple[Path, Path],
    ) -> None:
        script = "printf '# \\302\\t\\211\\n' > .github/workflows/ci.yaml"
        self.deliver(setup, tmp_path, monkeypatch, gpg_home[1], script)
        assert main(["77", "5", "--yes"]) == 0
        path = "agent/held-77:.github/workflows/ci.yaml"
        blob = subprocess.check_output(["git", "show", path], cwd=setup.origin)
        assert blob == b"# \xc2\t\x89\n"

    def test_should_push_the_held_files_to_the_branch_of_the_pr(
        self,
        setup: Setup,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_home: tuple[Path, Path],
    ) -> None:
        git(setup.checkout, "push", "--quiet", "origin", "HEAD:refs/heads/pr-branch")
        monkeypatch.setenv("FAKE_PR_BRANCH", "pr-branch")
        info = self.deliver(
            setup, tmp_path, monkeypatch, gpg_home[1], MIXED, "--pr", "3"
        )
        assert info["branch"] == "pr-branch"
        assert info["pr"] == 3
        assert "fixed.txt" in tree(setup.origin, "pr-branch")
        assert ".github/workflows/ci.yaml" not in tree(setup.origin, "pr-branch")
        [comment] = self.comments(tmp_path)
        assert "Done." in comment
        assert "`.github/workflows/ci.yaml`" in comment
        assert main(["77", "5", "--yes"]) == 0
        assert ".github/workflows/ci.yaml" in tree(setup.origin, "pr-branch")
        assert branches(setup.origin) == ["main", "pr-branch"]
