#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import re
import subprocess
from pathlib import Path

from scripts_common import read_lines, stub_env, write_stubs

INFRA = Path(__file__).resolve().parents[3] / "infra"
SCRIPT = INFRA / "agent-runner" / "provision.sh"
PACKAGE = INFRA / "agent-cli" / "package.json"

# Serves $SERVED for package.json, or fails as curl -f does on a 404.
CURL = """#!/usr/bin/env bash
[ "${@: -1}" = https://example.com/infra/agent-cli/package.json ] || exit 22
cat "$SERVED" 2> /dev/null || exit 22
"""
NPM = """#!/usr/bin/env bash
printf '%s\\n' "$@" >> "$LOG"
"""


def install(
    tmp_path: Path, served: Path
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    """Runs the part of provision.sh that installs the agent CLIs, and returns the
    result and the arguments of npm."""
    block = re.search(
        r"^CLIS=.*?^npm install[^\n]*$", SCRIPT.read_text(), re.MULTILINE | re.DOTALL
    )
    assert block is not None
    bin_dir = write_stubs(tmp_path / "bin", {"curl": CURL, "npm": NPM})
    log = tmp_path / "log"
    script = f"RAW_URL=https://example.com PNPM_VERSION=1.2.3\n{block[0]}"
    result = subprocess.run(
        ["bash", "-c", f"set -euo pipefail\n{script}"],
        env=stub_env(bin_dir, LOG=str(log), SERVED=str(served)),
        capture_output=True,
        text=True,
    )
    return result, read_lines(log)


class TestSeatProvision:
    """Tests for the agent CLIs that provision.sh installs on a new seat."""

    def test_should_install_the_pinned_versions(self, tmp_path: Path) -> None:
        result, args = install(tmp_path, PACKAGE)
        assert result.returncode == 0, result.stderr
        pins = json.loads(PACKAGE.read_text())["dependencies"]
        assert set(pins) == {"@anthropic-ai/claude-code", "@openai/codex"}
        assert args == [
            "install",
            "-g",
            "pnpm@1.2.3",
            *(f"{name}@{version}" for name, version in pins.items()),
        ]

    def test_should_install_nothing_without_the_pins(self, tmp_path: Path) -> None:
        result, args = install(tmp_path, tmp_path / "missing")
        assert result.returncode != 0
        assert args == []
