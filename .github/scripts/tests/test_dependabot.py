#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import tomllib
from fnmatch import fnmatch
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[3]
ECOSYSTEMS = {
    "Cargo.lock": "cargo",
    "go.sum": "gomod",
    "pnpm-lock.yaml": "npm",
    "uv.lock": "uv",
}


def locked_directories() -> list[tuple[str, str]]:
    """Returns the ecosystem and directory of each lockfile with outside packages."""
    paths = subprocess.run(
        ["git", "ls-files", *(f":(glob)**/{name}" for name in ECOSYSTEMS)],
        cwd=ROOT,
        check=True,
        capture_output=True,
        text=True,
    ).stdout.splitlines()
    found: list[tuple[str, str]] = []
    for path in map(Path, paths):
        if path.name == "uv.lock" and "registry = " not in (ROOT / path).read_text():
            continue
        directory = path.parent.as_posix()
        found.append(
            (ECOSYSTEMS[path.name], "/" if directory == "." else f"/{directory}")
        )
    return found


def npm_directories() -> list[str]:
    """Returns the directories below the root that Dependabot updates as npm."""
    config = yaml.safe_load((ROOT / ".github" / "dependabot.yml").read_text())
    found: list[str] = []
    for update in config["updates"]:
        if update["package-ecosystem"] != "npm":
            continue
        dirs = update.get("directories") or [update["directory"]]
        found += [d for d in dirs if d.strip("/")]
    return found


def uv_workspace_packages() -> list[str]:
    """Returns the name of each member of the root uv workspace."""
    root = tomllib.loads((ROOT / "pyproject.toml").read_text())
    return [
        tomllib.loads((ROOT / member / "pyproject.toml").read_text())["project"]["name"]
        for member in root["tool"]["uv"]["workspace"]["members"]
    ]


class TestDependabot:
    @pytest.mark.parametrize(("ecosystem", "directory"), locked_directories())
    def test_should_label_the_updates_of_each_lockfile_for_human_review(
        self, ecosystem: str, directory: str
    ) -> None:
        # Auto-merge ignores a pull request with no review label. A security update of a
        # directory that has no entry gets only the default labels.
        config = yaml.safe_load((ROOT / ".github" / "dependabot.yml").read_text())
        [update] = [
            u
            for u in config["updates"]
            if u["package-ecosystem"] == ecosystem
            and directory in (u.get("directories") or [u["directory"]])
        ]
        assert "review/human" in update["labels"]

    @pytest.mark.parametrize("package", uv_workspace_packages())
    def test_should_ignore_each_package_of_the_uv_workspace(self, package: str) -> None:
        # Dependabot otherwise tries the published version, which cannot resolve.
        config = yaml.safe_load((ROOT / ".github" / "dependabot.yml").read_text())
        [uv] = [u for u in config["updates"] if u["package-ecosystem"] == "uv"]
        ignored = [rule["dependency-name"] for rule in uv["ignore"]]
        assert any(fnmatch(package, pattern) for pattern in ignored)

    @pytest.mark.parametrize("directory", npm_directories())
    def test_should_give_each_npm_directory_its_own_pnpm_workspace(
        self, directory: str
    ) -> None:
        # Dependabot reads pnpm-workspace.yaml and pnpm-lock.yaml from a parent
        # directory when the directory has none, and then refuses to update it.
        path = ROOT / directory.strip("/")
        assert (path / "pnpm-workspace.yaml").is_file()
        assert (path / "pnpm-lock.yaml").is_file()
        assert not (path / "package-lock.json").exists()

    @pytest.mark.parametrize("directory", npm_directories())
    def test_should_keep_each_npm_directory_out_of_the_github_folder(
        self, directory: str
    ) -> None:
        # GitHub refuses a Dependabot pull request that changes an npm file there.
        assert not directory.startswith("/.github/")

    def test_should_skip_the_copyright_check_for_every_pnpm_lockfile(self) -> None:
        # pnpm drops comments when it rewrites a lockfile, so a header cannot stay.
        ignored = (ROOT / ".copyrightignore").read_text().splitlines()
        assert "*pnpm-lock.yaml" in ignored
