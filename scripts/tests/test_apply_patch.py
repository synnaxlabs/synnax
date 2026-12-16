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
from scripts_common import git

from agent.agent import encrypt
from agent.apply_patch import main

FAKE_GH = """#!/usr/bin/env python3
import os, shutil, sys
args = sys.argv[1:]
if args[:3] == ["api", "--include", "user"]:
    print("HTTP/2.0 200 OK")
    if os.environ["FAKE_SCOPES"] != "none":
        print("X-Oauth-Scopes: " + os.environ["FAKE_SCOPES"])
    print()
    print("{}")
elif args[:2] == ["run", "download"]:
    into = args[args.index("--dir") + 1]
    shutil.copytree(os.environ["FAKE_ARTIFACT"], os.path.join(into, "agent-change-9"))
else:
    sys.exit("unexpected gh call: " + " ".join(args))
"""

IDENTITY = ("-c", "user.name=t", "-c", "user.email=t@t")


@dataclass
class Setup:
    checkout: Path
    origin: Path
    artifact: Path
    start: str

    def save(self, *, patch: str, branch: str, key: Path) -> None:
        held = [".github/workflows/ci.yaml"]
        info = {"branch": branch, "pr": None, "start": self.start, "held": held}
        self.artifact.mkdir(exist_ok=True)
        (self.artifact / "change.json").write_text(json.dumps(info))
        (self.artifact / "change.patch.asc").write_text(encrypt(patch, recipient=key))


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
    git(checkout, "add", "--all")
    git(checkout, *IDENTITY, "commit", "-qm", "start")
    git(checkout, "push", "--quiet", "origin", "HEAD:refs/heads/main")
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    (bin_dir / "gh").write_text(FAKE_GH)
    (bin_dir / "gh").chmod(0o755)
    artifact = tmp_path / "artifact"
    monkeypatch.setenv(
        "PATH", f"{bin_dir}:/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin"
    )
    monkeypatch.setenv("FAKE_SCOPES", "repo, workflow")
    monkeypatch.setenv("FAKE_ARTIFACT", str(artifact))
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
    (work / ".github/workflows").mkdir(parents=True)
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
        assert set(tree.splitlines()) == {
            "README.md",
            "fixed.txt",
            ".github/workflows/ci.yaml",
        }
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
