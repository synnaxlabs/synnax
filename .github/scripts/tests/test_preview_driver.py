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

SCRIPT = Path(__file__).resolve().parents[1] / "preview_driver.sh"

# Writes the lines of the file "cache" to GITHUB_OUTPUT, as the cache check would.
FAKE_CACHE = """#!/usr/bin/env bash
cat "$FAKE_DIR/cache" >> "$GITHUB_OUTPUT"
"""

# Prints the rows of artifact page N from the file "page_N", and fails when the file
# "api_fails" exists.
FAKE_GH_API = """#!/usr/bin/env bash
echo "gh_api $*" >> "$FAKE_DIR/calls"
[[ ! -f "$FAKE_DIR/api_fails" ]] || exit 1
page=${1##*page=}
cat "$FAKE_DIR/page_$page" 2> /dev/null || true
"""

NO_RUN = 'SKIP_BUILD=false\nDRIVER_REF_RUN_ID={"linux":""}\n'

FAKE_GH = """#!/usr/bin/env bash
echo "gh $*" >> "$FAKE_DIR/calls"
dir=${*: -1}
echo binary > "$dir/synnax-driver-v1-linux"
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
        bin_dir = path / "bin"
        bin_dir.mkdir()
        for target, body in (
            (scripts / "check_artifact_cache.sh", FAKE_CACHE),
            (scripts / "gh_api.sh", FAKE_GH_API),
            (bin_dir / "gh", FAKE_GH),
            (bin_dir / "strip", FAKE_STRIP),
        ):
            target.write_text(body)
            target.chmod(0o755)
        (path / "calls").touch()
        (path / "cache").touch()
        self.output = path / "output"
        self.output.touch()
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
            "FAKE_DIR": str(path),
            "GITHUB_OUTPUT": str(self.output),
            "GITHUB_HEAD_SHA": "abc",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
        }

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
        assert checkout.driver().read_text() == "binary\n"
        assert os.access(checkout.driver(), os.X_OK)
        assert "strip core/pkg/driver/assets/driver" in checkout.calls()
        assert "integration run 41" in checkout.output.read_text()

    def test_should_take_the_run_of_a_full_reuse(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text("SKIP_BUILD=true\nREF_RUN_ID=42\n")
        assert checkout.run().returncode == 0
        assert any(c.startswith("gh run download 42 ") for c in checkout.calls())

    def test_should_fall_back_to_the_merge_queue(self, checkout: Checkout) -> None:
        (checkout.path / "cache").write_text(NO_RUN)
        (checkout.path / "page_1").write_text(
            "false sy-1-fix 40\ntrue gh-readonly-queue/main/pr-1 41\n"
            "false gh-readonly-queue/main/pr-2 43\n"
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
        (checkout.path / "page_1").write_text("false sy-1-fix 40\n")
        (checkout.path / "page_2").write_text("false gh-readonly-queue/main/pr-2 44\n")
        assert checkout.run().returncode == 0
        assert any(c.startswith("gh run download 44 ") for c in checkout.calls())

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
