#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import hashlib
import os
import shutil
import subprocess
from pathlib import Path

import pytest
import yaml

SCRIPTS = Path(__file__).resolve().parents[1]

DOCKERFILE = """FROM scratch
COPY x/go ./x/go
COPY core ./core
"""

# Answers "docker manifest inspect <image>" with success only for the images listed in
# the file "images", and with the error GHCR gives an expired token for the others.
FAKE_DOCKER = """#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_DIR/calls"
grep -qxF "$3" "$FAKE_DIR/images" 2> /dev/null && exit 0
echo "denied: denied" >&2
exit 1
"""


class Repo:
    """A Git repository with a Core Dockerfile, the scripts, and a fake Docker."""

    def __init__(self, path: Path) -> None:
        self.path = path / "repo"
        self.output = path / "output"
        self.stderr = ""
        self.images = path / "images"
        bin_dir = path / "bin"
        bin_dir.mkdir()
        docker = bin_dir / "docker"
        docker.write_text(FAKE_DOCKER)
        docker.chmod(0o755)
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
            "FAKE_DIR": str(path),
            "GITHUB_OUTPUT": str(self.output),
            "GIT_AUTHOR_NAME": "test",
            "GIT_AUTHOR_EMAIL": "test@example.com",
            "GIT_COMMITTER_NAME": "test",
            "GIT_COMMITTER_EMAIL": "test@example.com",
        }
        self.path.mkdir()
        self.git("init", "--quiet", "--initial-branch=main")
        scripts = self.path / ".github" / "scripts"
        scripts.mkdir(parents=True)
        for name in ("docker_source_tag.sh", "preview_core_image.sh"):
            shutil.copy(SCRIPTS / name, scripts / name)
        self.write(".github/workflows/build.docker.yaml", "name: Build - Docker\n")
        self.write(".dockerignore", "*\n")
        self.write("core/Dockerfile", DOCKERFILE)
        self.write("core/main.go", "package main\n")
        self.write("x/go/x.go", "package x\n")
        self.write("console/app.ts", "export {};\n")
        self.commit("initial")

    def git(self, *args: str) -> str:
        return subprocess.run(
            ["git", *args],
            cwd=self.path,
            env=self.env,
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()

    def write(self, path: str, text: str) -> None:
        file = self.path / path
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(text)

    def commit(self, message: str) -> str:
        self.git("add", "--all")
        self.git("commit", "--quiet", "--message", message)
        return self.git("rev-parse", "HEAD")

    def tag(self, commit: str = "HEAD") -> str:
        result = subprocess.run(
            [".github/scripts/docker_source_tag.sh", "core/Dockerfile", commit],
            cwd=self.path,
            env=self.env,
            check=True,
            capture_output=True,
            text=True,
        )
        return result.stdout.strip()

    def built(self, commit: str) -> None:
        with self.images.open("a") as file:
            file.write(f"ghcr.io/synnaxlabs/synnax:{self.tag(commit)}\n")

    def pull_request(self, path: str, text: str) -> None:
        """Commits a change on a branch and merges it as GitHub's merge commit."""
        main = self.git("rev-parse", "HEAD")
        self.git("checkout", "--quiet", "-b", "change")
        self.write(path, text)
        self.commit("change")
        self.git("checkout", "--quiet", "--detach", main)
        self.git("merge", "--quiet", "--no-ff", "--message", "merge", "change")

    def find(self) -> dict[str, str]:
        result = subprocess.run(
            [".github/scripts/preview_core_image.sh", "ghcr.io/synnaxlabs/synnax"],
            cwd=self.path,
            env=self.env,
            capture_output=True,
            text=True,
        )
        assert result.returncode == 0, result.stderr
        self.stderr = result.stderr
        if not self.output.exists():
            return {}
        lines = self.output.read_text().splitlines()
        return dict(line.split("=", 1) for line in lines)


@pytest.fixture
def repo(tmp_path: Path) -> Repo:
    return Repo(tmp_path)


class TestSourceTag:
    """Tests for the tag of the image a Dockerfile builds at a commit."""

    def test_should_hash_the_objects_of_the_copied_and_build_paths(
        self, repo: Repo
    ) -> None:
        objects = repo.git(
            "rev-parse",
            "HEAD:x/go",
            "HEAD:core",
            "HEAD:core/Dockerfile",
            "HEAD:.dockerignore",
            "HEAD:.github/workflows/build.docker.yaml",
        )
        digest = hashlib.sha256(f"{objects}\n".encode()).hexdigest()[:32]
        assert repo.tag() == f"src-{digest}"

    def test_should_change_with_a_copied_path(self, repo: Repo) -> None:
        before = repo.tag()
        repo.write("x/go/x.go", "package x\n\nconst A = 1\n")
        repo.commit("x")
        assert repo.tag() != before

    def test_should_keep_the_tag_for_other_paths(self, repo: Repo) -> None:
        before = repo.tag()
        repo.write("console/app.ts", "export const a = 1;\n")
        repo.commit("console")
        assert repo.tag() == before

    def test_should_read_an_older_commit(self, repo: Repo) -> None:
        first = repo.git("rev-parse", "HEAD")
        before = repo.tag()
        repo.write("core/main.go", "package main\n\nfunc main() {}\n")
        repo.commit("core")
        assert repo.tag(first) == before


class TestFind:
    """Tests for finding a Core image of main for a pull request."""

    def test_should_take_the_image_of_the_newest_main_commit(self, repo: Repo) -> None:
        main = repo.git("rev-parse", "HEAD")
        repo.built(main)
        repo.pull_request("console/app.ts", "export const a = 1;\n")
        assert repo.find() == {
            "image": f"ghcr.io/synnaxlabs/synnax:{repo.tag(main)}",
            "commit": main,
        }

    def test_should_take_an_older_image_with_the_same_go_code(self, repo: Repo) -> None:
        old = repo.git("rev-parse", "HEAD")
        repo.built(old)
        # A new tag with the same Go code, whose image CI has not pushed yet.
        repo.write(".dockerignore", "*\n!core\n")
        repo.commit("dockerignore")
        repo.pull_request("console/app.ts", "export const a = 1;\n")
        assert repo.find()["commit"] == old

    @pytest.mark.parametrize("path", ["core/main.go", "x/go/x.go"])
    def test_should_skip_an_older_image_with_other_go_code(
        self, repo: Repo, path: str
    ) -> None:
        repo.built(repo.git("rev-parse", "HEAD"))
        repo.write(path, "changed on main\n")
        repo.commit("main")
        repo.pull_request("console/app.ts", "export const a = 1;\n")
        assert repo.find() == {}

    def test_should_find_nothing_for_a_go_change(self, repo: Repo) -> None:
        repo.built(repo.git("rev-parse", "HEAD"))
        repo.pull_request("x/go/x.go", "package x\n\nconst A = 1\n")
        assert repo.find() == {}

    @pytest.mark.parametrize("path", ["schemas/channel.oracle", "core/go.sum"])
    def test_should_find_nothing_for_a_schema_or_module_change(
        self, repo: Repo, path: str
    ) -> None:
        repo.built(repo.git("rev-parse", "HEAD"))
        repo.pull_request(path, "changed\n")
        assert repo.find() == {}

    def test_should_find_nothing_without_an_image(self, repo: Repo) -> None:
        repo.pull_request("console/app.ts", "export const a = 1;\n")
        assert repo.find() == {}

    def test_should_print_the_error_of_a_failed_lookup(self, repo: Repo) -> None:
        repo.pull_request("console/app.ts", "export const a = 1;\n")
        assert repo.find() == {}
        assert "denied: denied" in repo.stderr

    def test_should_check_each_tag_once(self, repo: Repo) -> None:
        repo.write("console/app.ts", "export const b = 2;\n")
        repo.commit("console")
        repo.pull_request("console/app.ts", "export const a = 1;\n")
        repo.find()
        calls = (repo.path.parent / "calls").read_text().splitlines()
        assert len(calls) == 1


def test_should_rebuild_each_image_when_its_tag_script_changes() -> None:
    """Each filter that rebuilds an image also reads the tag script."""
    filters = yaml.safe_load((SCRIPTS.parent / "filters.yaml").read_text())
    images = [
        paths
        for paths in filters.values()
        if ".github/workflows/build.docker.yaml" in paths
    ]
    assert len(images) == 2
    for paths in images:
        assert ".github/scripts/docker_source_tag.sh" in paths
