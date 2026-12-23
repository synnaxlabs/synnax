#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import write_stubs

ROOT = Path(__file__).resolve().parents[2]


class Repo:
    """A Git repository with the fix scripts, a Prettier that changes nothing, and no
    other formatter on PATH."""

    def __init__(self, path: Path) -> None:
        self.path = path
        for f in [
            "scripts/fix.sh",
            "scripts/update_copyrights.sh",
            "scripts/common/copyright.sh",
        ]:
            (path / f).parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(ROOT / f, path / f)
        (path / "licenses/headers").mkdir(parents=True)
        shutil.copy(ROOT / "licenses/headers/template.txt", path / "licenses/headers")
        self.env = {**os.environ, "PATH": "/usr/bin:/bin"}
        self.git("init", "-q", "-b", "main")
        self.git("add", ".")
        self.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "i")
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")
        bin_dir = write_stubs(path / "node_modules/.bin", {"prettier": "#!/bin/bash\n"})
        self.prettier = bin_dir / "prettier"
        (path / ".git/info/exclude").write_text("node_modules/\n")

    def git(self, *args: str) -> str:
        return subprocess.run(
            ["git", *args],
            cwd=self.path,
            env=self.env,
            check=True,
            capture_output=True,
            text=True,
        ).stdout

    def fix(
        self, *args: str, cwd: Path | None = None
    ) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            ["bash", str(self.path / "scripts/fix.sh"), *args],
            cwd=cwd or self.path,
            env=self.env,
            capture_output=True,
            text=True,
        )

    def install_hooks(self) -> None:
        shutil.copytree(ROOT / ".githooks", self.path / ".githooks")
        package = json.loads((ROOT / "package.json").read_text())
        subprocess.run(
            package["scripts"]["prepare"],
            shell=True,
            cwd=self.path,
            env=self.env,
            check=True,
        )

    def commit(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            ["git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"],
            cwd=self.path,
            env=self.env,
            capture_output=True,
            text=True,
        )

    def merge(self, *branches: str) -> None:
        """Starts a merge and leaves it uncommitted, with or without a conflict."""
        user = ["-c", "user.name=t", "-c", "user.email=t@t"]
        subprocess.run(
            ["git", *user, "merge", "-q", "--no-ff", "--no-commit", *branches],
            cwd=self.path,
            env=self.env,
            capture_output=True,
        )
        assert (self.path / ".git/MERGE_HEAD").exists()

    def write(self, name: str, text: str) -> None:
        (self.path / name).parent.mkdir(parents=True, exist_ok=True)
        (self.path / name).write_text(text)

    def header(self, name: str) -> bool:
        return "Copyright" in (self.path / name).read_text()


@pytest.fixture
def repo(tmp_path: Path) -> Repo:
    (tmp_path / "repo").mkdir()
    return Repo(tmp_path / "repo")


def clang_format(repo: Repo, *, body: str) -> None:
    """Puts scripts/clang_format.sh and a clang-format that runs body on PATH."""
    shutil.copy(ROOT / "scripts/clang_format.sh", repo.path / "scripts")
    clang = f'#!/bin/bash\n[ "$1" = --version ] && exit 0\n{body}\n'
    bin = write_stubs(repo.path.parent / "bin", {"clang-format": clang})
    repo.env["PATH"] = f"{bin}:{repo.env['PATH']}"


def golangci_lint(repo: Repo) -> None:
    """Puts a golangci-lint on PATH whose fmt appends a line to each file it gets."""
    lint = (
        '#!/bin/bash\n[ "$1" = fmt ] || exit 1\n'
        'for f in "${@:2}"; do echo "// fmt" >> "$f"; done\n'
    )
    bin = write_stubs(repo.path.parent / "bin", {"golangci-lint": lint})
    repo.env["PATH"] = f"{bin}:{repo.env['PATH']}"


def uv(repo: Repo) -> Path:
    """Puts a uv on PATH that logs each call's arguments, and returns the log."""
    log = repo.path.parent / "uv.log"
    bin = write_stubs(
        repo.path.parent / "bin", {"uv": f'#!/bin/bash\necho "$*" >> {log}\n'}
    )
    repo.env["PATH"] = f"{bin}:{repo.env['PATH']}"
    return log


class TestFix:
    """Runs fix.sh in each of its modes."""

    def test_should_add_headers_to_untracked_files(self, repo: Repo) -> None:
        repo.write("a.sh", "echo a\n")
        assert repo.fix().returncode == 0
        assert repo.header("a.sh")

    def test_should_stage_fixes_to_staged_files(self, repo: Repo) -> None:
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        result = repo.fix("--staged")
        assert result.returncode == 0
        assert "fixed a.sh" in result.stdout
        assert "Copyright" in repo.git("show", ":a.sh")
        assert repo.git("diff", "--name-only") == ""

    def test_should_fix_staged_copy_of_partially_staged_files(self, repo: Repo) -> None:
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        repo.write("a.sh", "echo a\necho b\n")
        assert repo.fix("--staged").returncode == 0
        staged = repo.git("show", ":a.sh")
        assert "Copyright" in staged
        assert "echo b" not in staged
        assert repo.git("diff", "-U0", "a.sh").splitlines()[-1] == "+echo b"

    def test_should_handle_quoted_filenames(self, repo: Repo) -> None:
        repo.write("é.sh", "echo a\n")
        repo.git("add", "é.sh")
        repo.write("é.sh", "echo a\necho b\n")
        assert repo.fix("--staged").returncode == 0
        staged = repo.git("show", ":é.sh")
        assert "Copyright" in staged
        assert "echo b" not in staged

    def test_should_fix_staged_copy_when_working_copy_is_fixed(
        self, repo: Repo
    ) -> None:
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        repo.fix("a.sh")
        assert repo.fix("--staged").returncode == 0
        assert "Copyright" in repo.git("show", ":a.sh")
        assert repo.git("diff", "--name-only") == ""

    def test_should_keep_the_working_copy_when_a_fixer_fails(self, repo: Repo) -> None:
        (repo.path / "scripts/update_copyrights.sh").write_text("exit 1\n")
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        repo.write("a.sh", "echo a\necho b\n")
        assert repo.fix("--staged").returncode == 1
        assert (repo.path / "a.sh").read_text() == "echo a\necho b\n"

    def test_should_pass_when_a_fixer_fails_on_the_working_copy(
        self, repo: Repo
    ) -> None:
        clang_format(
            repo, body='for f in "${@:2}"; do ! grep -q broken "$f" || exit 1; done'
        )
        repo.write("a.cpp", "int a;\n")
        repo.git("add", "a.cpp")
        repo.write("a.cpp", "int a;\nbroken\n")
        assert repo.fix("--staged").returncode == 0
        assert "Copyright" in repo.git("show", ":a.cpp")
        assert (repo.path / "a.cpp").read_text().endswith("int a;\nbroken\n")

    def test_should_resolve_paths_from_the_caller(self, repo: Repo) -> None:
        repo.write("sub/a.sh", "echo a\n")
        assert repo.fix("a.sh", cwd=repo.path / "sub").returncode == 0
        assert repo.header("sub/a.sh")

    def test_should_keep_unstaged_mode_changes(self, repo: Repo) -> None:
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        (repo.path / "a.sh").chmod(0o755)
        assert repo.fix("--staged").returncode == 0
        assert (repo.path / "a.sh").stat().st_mode & 0o111
        assert "Copyright" in repo.git("show", ":a.sh")

    def test_should_keep_unstaged_symlinks(self, repo: Repo) -> None:
        repo.write("a.sh", "echo a\n")
        repo.write("b.sh", "echo b\n")
        repo.git("add", "a.sh")
        (repo.path / "a.sh").unlink()
        (repo.path / "a.sh").symlink_to("b.sh")
        assert repo.fix("--staged").returncode == 0
        assert (repo.path / "a.sh").is_symlink()
        assert "Copyright" in repo.git("show", ":a.sh")
        assert not repo.header("b.sh")

    def test_should_pass_cpp_filenames_whole(self, repo: Repo) -> None:
        clang_format(repo, body='for f in "${@:2}"; do echo \'// ok\' >> "$f"; done')
        repo.write("a b.cpp", "int a;\n")
        assert repo.fix("a b.cpp").returncode == 0
        assert (repo.path / "a b.cpp").read_text().endswith("// ok\n")

    def test_should_keep_ruff_excludes_for_named_files(self, repo: Repo) -> None:
        log = uv(repo)
        repo.write("a.py", "a = 1\n")
        assert repo.fix("a.py").returncode == 0
        calls = log.read_text().splitlines()
        assert len(calls) == 2
        assert all("--force-exclude" in c and c.endswith("-- a.py") for c in calls)

    def test_should_leave_go_files_in_testdata_unformatted(self, repo: Repo) -> None:
        golangci_lint(repo)
        repo.write("a/testdata/src/a.go", "package a\n")
        repo.write("a/a.go", "package a\n")
        assert repo.fix("a/testdata/src/a.go", "a/a.go").returncode == 0
        assert "// fmt" not in (repo.path / "a/testdata/src/a.go").read_text()
        assert "// fmt" in (repo.path / "a/a.go").read_text()

    def test_should_fail_when_clang_format_fails(self, repo: Repo) -> None:
        clang_format(repo, body="exit 1")
        repo.write("a.cpp", "int a;\n")
        assert repo.fix("a.cpp").returncode != 0

    @pytest.mark.parametrize("name", ["a.md", "a.svg", "hooks/pre-commit"])
    def test_should_fail_when_prettier_is_missing_for_a_file(
        self, repo: Repo, name: str
    ) -> None:
        repo.prettier.unlink()
        repo.write(name, "a\n")
        result = repo.fix(name)
        assert result.returncode != 0
        assert f"Run pnpm install to format {name}" in result.stderr

    def test_should_fail_when_prettier_is_missing_for_a_file_put_back_in(
        self, repo: Repo
    ) -> None:
        repo.prettier.unlink()
        repo.write(".gitignore", "a/*\n!a/b.md\n")
        repo.write("a/b.md", "a\n")
        assert repo.fix("a/b.md").returncode != 0

    def test_should_pass_when_no_file_needs_the_missing_prettier(
        self, repo: Repo
    ) -> None:
        repo.prettier.unlink()
        repo.write(".prettierignore", "*.mod\n")
        files = ["a.go", "go.mod", "go.sum", "b/go.sum"]
        for name in files:
            repo.write(name, "a\n")
        assert repo.fix(*files).returncode == 0

    def test_should_ignore_unstaged_files(self, repo: Repo) -> None:
        repo.write("a.sh", "echo a\n")
        assert repo.fix("--staged").returncode == 0
        assert not repo.header("a.sh")

    def test_should_pass_when_no_staged_file_needs_a_header(self, repo: Repo) -> None:
        repo.write("a.md", "# a\n")
        repo.git("add", "a.md")
        assert repo.fix("--staged").returncode == 0
        assert not repo.header("a.md")


class TestPreCommitHook:
    """Commits through the pre-commit hook."""

    def test_should_commit_fixes(self, repo: Repo) -> None:
        repo.install_hooks()
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        assert repo.commit().returncode == 0
        assert "Copyright" in repo.git("show", "HEAD:a.sh")
        assert repo.git("status", "--porcelain", "a.sh") == ""

    def test_should_commit_an_analyzer_fixture_unformatted(self, repo: Repo) -> None:
        golangci_lint(repo)
        repo.install_hooks()
        fixture = "x/analyzers/a/testdata/src/a/a.go"
        repo.write(fixture, "package a\n")
        repo.git("add", fixture)
        assert repo.commit().returncode == 0
        assert "// fmt" not in repo.git("show", f"HEAD:{fixture}")
        assert repo.git("status", "--porcelain", fixture) == ""

    def test_should_commit_only_the_staged_copy(self, repo: Repo) -> None:
        repo.install_hooks()
        repo.write("a.sh", "echo a\n")
        repo.git("add", "a.sh")
        repo.write("a.sh", "echo a\necho b\n")
        assert repo.commit().returncode == 0
        committed = repo.git("show", "HEAD:a.sh")
        assert "Copyright" in committed
        assert "echo b" not in committed
        assert repo.git("diff", "-U0", "a.sh").splitlines()[-1] == "+echo b"


class TestMergeCommit:
    """Commits a merge through the pre-commit hook. No file on a branch has a header, so
    a header shows that the hook fixed the file."""

    @pytest.fixture
    def merging(self, repo: Repo) -> Repo:
        """A repository on branch work, where work and main both changed a b.sh, and
        main added c d.sh and changed e.sh."""
        for name in ["a b.sh", "e.sh"]:
            repo.write(name, "echo base\n")
        self.commit_all(repo)
        repo.git("checkout", "-qb", "work")
        repo.write("a b.sh", "echo work\n")
        self.commit_all(repo)
        repo.git("checkout", "-q", "main")
        for name in ["a b.sh", "c d.sh", "e.sh"]:
            repo.write(name, "echo main\n")
        self.commit_all(repo)
        repo.git("checkout", "-q", "work")
        repo.install_hooks()
        return repo

    @staticmethod
    def commit_all(repo: Repo) -> None:
        repo.git("add", ".")
        assert repo.commit().returncode == 0

    @staticmethod
    def resolve(repo: Repo) -> None:
        repo.write("a b.sh", "echo both\n")
        repo.git("add", "a b.sh")

    @staticmethod
    def fixed(repo: Repo) -> set[str]:
        names = repo.git("ls-tree", "--name-only", "HEAD").splitlines()
        return {
            n
            for n in names
            if n.endswith(".sh") and "Copyright" in repo.git("show", f"HEAD:{n}")
        }

    def test_should_fix_only_the_resolved_conflict(self, merging: Repo) -> None:
        merging.merge("main")
        self.resolve(merging)
        assert merging.commit().returncode == 0
        assert self.fixed(merging) == {"a b.sh"}
        assert merging.git("status", "--porcelain", "*.sh") == ""

    def test_should_fix_the_resolved_conflict_with_an_order_file(
        self, merging: Repo
    ) -> None:
        (merging.path / ".git/order").write_text("e.sh\n")
        merging.git("config", "diff.orderFile", ".git/order")
        merging.merge("main")
        self.resolve(merging)
        assert merging.commit().returncode == 0
        assert self.fixed(merging) == {"a b.sh"}

    def test_should_fix_files_edited_during_the_merge(self, merging: Repo) -> None:
        merging.merge("main")
        self.resolve(merging)
        merging.write("c d.sh", "echo edited\n")
        merging.write("f.sh", "echo new\n")
        merging.git("add", "c d.sh", "f.sh")
        assert merging.commit().returncode == 0
        assert self.fixed(merging) == {"a b.sh", "c d.sh", "f.sh"}

    def test_should_fix_nothing_when_each_file_matches_a_parent(
        self, merging: Repo
    ) -> None:
        merging.merge("main")
        merging.git("checkout", "--theirs", "a b.sh")
        merging.git("add", "a b.sh")
        assert merging.commit().returncode == 0
        assert self.fixed(merging) == set()

    def test_should_fix_only_the_staged_copy(self, merging: Repo) -> None:
        merging.merge("main")
        self.resolve(merging)
        merging.write("a b.sh", "echo both\necho later\n")
        merging.write("c d.sh", "echo later\n")
        assert merging.commit().returncode == 0
        assert self.fixed(merging) == {"a b.sh"}
        assert "later" not in merging.git("show", "HEAD:a b.sh")
        assert (merging.path / "a b.sh").read_text().endswith("echo later\n")
        assert (merging.path / "c d.sh").read_text() == "echo later\n"

    def test_should_skip_files_from_each_parent_of_an_octopus_merge(
        self, repo: Repo
    ) -> None:
        for branch in ["one", "two"]:
            repo.git("checkout", "-qb", branch, "main")
            repo.write(f"{branch}.sh", "echo a\n")
            self.commit_all(repo)
        repo.git("checkout", "-qb", "work", "main")
        repo.write("work.sh", "echo a\n")
        self.commit_all(repo)
        repo.install_hooks()
        repo.merge("one", "two")
        repo.write("two.sh", "echo edited\n")
        repo.write("new.sh", "echo new\n")
        repo.git("add", "two.sh", "new.sh")
        assert repo.commit().returncode == 0
        assert len(repo.git("log", "-1", "--format=%P").split()) == 3
        assert self.fixed(repo) == {"two.sh", "new.sh"}

    def test_should_fix_every_staged_file_after_the_merge(self, merging: Repo) -> None:
        merging.merge("main")
        self.resolve(merging)
        assert merging.commit().returncode == 0
        merging.write("c d.sh", "echo after\n")
        merging.git("add", "c d.sh")
        assert merging.commit().returncode == 0
        assert self.fixed(merging) == {"a b.sh", "c d.sh"}
