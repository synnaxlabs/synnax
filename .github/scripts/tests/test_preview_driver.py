#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import git, init_repo, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "preview_driver.sh"

# Writes the lines of the file "cache" to GITHUB_OUTPUT, as the cache check would.
FAKE_CACHE = """#!/usr/bin/env bash
cat "$FAKE_DIR/cache" >> "$GITHUB_OUTPUT"
"""

# Prints the rows of artifact page N from the file "page_N", or the head of a run from
# the file "built". It fails when the file "api_fails" exists.
FAKE_GH_API = """#!/usr/bin/env bash
echo "gh_api $*" >> "$FAKE_DIR/calls"
[[ ! -f "$FAKE_DIR/api_fails" ]] || exit 1
if [[ $1 == */runs/* ]]; then
    cat "$FAKE_DIR/built"
    exit
fi
page=${1##*page=}
cat "$FAKE_DIR/page_$page" 2> /dev/null || true
"""

NO_RUN = 'SKIP_BUILD=false\nDRIVER_REF_RUN_ID={"linux":""}\n'

FAKE_GH = """#!/usr/bin/env bash
echo "gh $*" >> "$FAKE_DIR/calls"
dir=${*: -1}
echo "binary $3" > "$dir/synnax-driver-v1-linux"
"""

FAKE_STRIP = """#!/usr/bin/env bash
echo "strip $*" >> "$FAKE_DIR/calls"
"""


class Checkout:
    """A checkout with the script next to a fake cache check, and fake gh and strip."""

    def __init__(self, path: Path) -> None:
        self.path = path
        scripts = path / ".github" / "scripts"
        scripts.mkdir(parents=True)
        shutil.copy(SCRIPT, scripts / SCRIPT.name)
        write_stubs(
            scripts, {"check_artifact_cache.sh": FAKE_CACHE, "gh_api.sh": FAKE_GH_API}
        )
        bin_dir = write_stubs(path / "bin", {"gh": FAKE_GH, "strip": FAKE_STRIP})
        (path / "calls").touch()
        (path / "cache").touch()
        init_repo(path)
        self.built(self.commit("name"))
        self.output = path / "output"
        self.output.touch()
        self.env = stub_env(
            bin_dir,
            FAKE_DIR=str(path),
            GITHUB_OUTPUT=str(self.output),
            GITHUB_HEAD_SHA="abc",
            GITHUB_REPOSITORY="synnaxlabs/synnax",
        )

    def commit(self, field: str) -> str:
        """Commits a protocol whose only message has the field, and returns the SHA."""
        (self.path / "task.proto").write_text(field)
        git(self.path, "add", "task.proto")
        git(self.path, "commit", "--quiet", "--allow-empty", "--message", field)
        return git(self.path, "rev-parse", "HEAD")

    def built(self, sha: str) -> None:
        """Sets the commit that the run of the cache check built."""
        (self.path / "built").write_text(sha)

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(self.path / ".github" / "scripts" / SCRIPT.name)],
            cwd=self.path,
            env=self.env,
            capture_output=True,
            text=True,
        )

    def calls(self) -> list[str]:
        return (self.path / "calls").read_text().splitlines()

    def driver(self) -> Path:
        return self.path / "core" / "pkg" / "driver" / "assets" / "driver"


@pytest.fixture
def checkout(tmp_path: Path) -> Checkout:
    return Checkout(tmp_path)


class TestPreviewDriver:
    """Tests for getting the Driver that a preview Core embeds."""

    def test_should_take_the_run_with_the_same_driver_sources(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(
            'SKIP_BUILD=false\nDRIVER_REF_RUN_ID={"linux":"41"}\n'
        )
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        download = next(c for c in checkout.calls() if c.startswith("gh run"))
        assert download.startswith(
            "gh run download 41 --repo synnaxlabs/synnax --name synnax-driver-linux"
        )
        assert checkout.driver().read_text() == "binary 41\n"
        assert os.access(checkout.driver(), os.X_OK)
        assert "strip core/pkg/driver/assets/driver" in checkout.calls()
        assert "integration run 41" in checkout.output.read_text()

    def test_should_refuse_the_same_driver_sources_with_another_protocol(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(
            'SKIP_BUILD=false\nDRIVER_REF_RUN_ID={"linux":"41"}\n'
        )
        checkout.built(checkout.commit("name"))
        sha = checkout.commit("handle")
        (checkout.path / "page_1").write_text(
            f"false gh-readonly-queue/main/pr-2 43 {sha}\n"
        )
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        assert checkout.driver().read_text() == "binary 43\n"
        assert "merge queue run 43" in checkout.output.read_text()

    def test_should_take_the_run_of_a_full_reuse(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text("SKIP_BUILD=true\nREF_RUN_ID=42\n")
        assert checkout.run().returncode == 0
        assert any(c.startswith("gh run download 42 ") for c in checkout.calls())

    def test_should_fall_back_to_the_merge_queue(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        sha = checkout.commit("name")
        (checkout.path / "page_1").write_text(
            f"false sy-1-fix 40 {sha}\ntrue gh-readonly-queue/main/pr-1 41 {sha}\n"
            f"false gh-readonly-queue/main/pr-2 43 {sha}\n"
        )
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        assert any(c.startswith("gh run download 43 ") for c in checkout.calls())
        assert "found=true" in checkout.output.read_text()
        assert "merge queue run 43" in checkout.output.read_text()

    def test_should_read_later_pages_for_the_merge_queue(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        sha = checkout.commit("name")
        (checkout.path / "page_1").write_text(f"false sy-1-fix 40 {sha}\n")
        (checkout.path / "page_2").write_text(
            f"false gh-readonly-queue/main/pr-2 44 {sha}\n"
        )
        assert checkout.run().returncode == 0
        assert any(c.startswith("gh run download 44 ") for c in checkout.calls())

    def test_should_skip_a_merge_queue_run_with_another_protocol(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        newer = checkout.commit("handle")
        same = checkout.commit("name")
        checkout.commit("name")
        (checkout.path / "page_1").write_text(
            f"false gh-readonly-queue/main/pr-3 45 {newer}\n"
            f"false gh-readonly-queue/main/pr-2 44 {same}\n"
        )
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        assert any(c.startswith("gh run download 44 ") for c in checkout.calls())

    def test_should_deploy_without_devices_when_no_run_has_the_protocol(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        other = checkout.commit("name")
        checkout.commit("handle")
        (checkout.path / "page_1").write_text(
            f"false gh-readonly-queue/main/pr-3 45 {other}\n"
            f"false gh-readonly-queue/main/pr-2 44 {'0' * 40}\n"
        )
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        # push_preview_images.sh refuses a note with another text.
        assert checkout.output.read_text() == (
            "found=false\n"
            "note=No integration run has a live Driver that fits this Core.\n"
        )
        assert not any(c.startswith("gh run") for c in checkout.calls())

    def test_should_stop_after_the_most_runs(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        other = checkout.commit("name")
        checkout.commit("handle")
        for page in range(1, 4):
            (checkout.path / f"page_{page}").write_text(
                f"false gh-readonly-queue/main/pr-2 44 {other}\n" * 100
            )
        assert checkout.run().returncode == 0
        assert len([c for c in checkout.calls() if c.startswith("gh_api")]) == 2

    def test_should_deploy_without_devices_when_no_run_has_a_driver(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        (checkout.path / "page_1").write_text("false sy-1-fix 40\n")
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        assert "no integration run" in result.stderr
        assert "found=false" in checkout.output.read_text()
        assert not checkout.driver().exists()
        assert not any(c.startswith("gh run") for c in checkout.calls())

    def test_should_stop_after_the_last_page(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        assert checkout.run().returncode == 0
        assert len([c for c in checkout.calls() if c.startswith("gh_api")]) == 1

    def test_should_stop_after_ten_pages(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        for page in range(1, 12):
            (checkout.path / f"page_{page}").write_text("false sy-1-fix 40\n")
        assert checkout.run().returncode == 0
        assert len([c for c in checkout.calls() if c.startswith("gh_api")]) == 10

    def test_should_deploy_without_devices_when_the_lookup_fails(
        self, checkout: Checkout
    ) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        (checkout.path / "api_fails").touch()
        result = checkout.run()
        assert result.returncode == 0, result.stderr
        assert "found=false" in checkout.output.read_text()
