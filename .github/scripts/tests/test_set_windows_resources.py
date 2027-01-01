#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

from scripts_common import read_lines, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "set_windows_resources.sh"

# Fails to start while $STATE/fails holds a count above zero, and counts it down. A
# patch fails when $STATE/signed exists.
GO = """#!/usr/bin/env bash
shift 2
echo "$*" >> "$LOG"
if [ "$1" = help ]; then
    fails=$(cat "$STATE/fails")
    [ "$fails" -eq 0 ] && exit 0
    echo $((fails - 1)) > "$STATE/fails"
    exit 1
fi
[ ! -e "$STATE/signed" ]
"""

# Ends its line with CRLF, as PowerShell does.
POWERSHELL = """#!/usr/bin/env bash
echo "read" >> "$LOG"
printf '%s\\r\\n' "$NAME"
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""

ARGS = ("core/synnax.exe", "core/winres.json", "0.63.0-rc.1")
PATCH = (
    "patch --no-backup --in core/winres.json --file-version 0.63.0-rc.1 "
    "--product-version 0.63.0-rc.1 core/synnax.exe"
)


def set_resources(
    tmp_path: Path,
    *args: str,
    fails: int = 0,
    signed: bool = False,
    name: str = "Synnax Core",
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    bin_dir = write_stubs(
        tmp_path / "bin", {"go": GO, "powershell": POWERSHELL, "sleep": SLEEP}
    )
    state = tmp_path / "state"
    state.mkdir()
    (state / "fails").write_text(str(fails))
    if signed:
        (state / "signed").touch()
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), *args],
        cwd=tmp_path,
        env=stub_env(bin_dir, LOG=str(log), STATE=str(state), NAME=name),
        capture_output=True,
        text=True,
    )
    return result, read_lines(log)


class TestSetWindowsResources:
    """Tests for giving a Windows program its name, icon, and version."""

    def test_should_patch_the_program_and_read_its_name(self, tmp_path: Path) -> None:
        result, calls = set_resources(tmp_path, *ARGS)
        assert result.returncode == 0
        assert calls == ["help", PATCH, "read"]
        assert result.stdout == "Windows shows core/synnax.exe as Synnax Core\n"

    def test_should_retry_the_download_with_a_growing_wait(
        self, tmp_path: Path
    ) -> None:
        result, calls = set_resources(tmp_path, *ARGS, fails=2)
        assert result.returncode == 0
        assert calls == ["help", "sleep 15", "help", "sleep 30", "help", PATCH, "read"]

    def test_should_fail_after_three_downloads(self, tmp_path: Path) -> None:
        result, calls = set_resources(tmp_path, *ARGS, fails=3)
        assert result.returncode == 1
        assert calls == ["help", "sleep 15", "help", "sleep 30", "help"]
        assert "::error::go-winres did not start in 3 attempts" in result.stdout

    def test_should_fail_when_the_program_is_signed(self, tmp_path: Path) -> None:
        result, calls = set_resources(tmp_path, *ARGS, signed=True)
        assert result.returncode == 1
        assert calls == ["help", PATCH]

    def test_should_fail_when_windows_reads_no_name(self, tmp_path: Path) -> None:
        result, _ = set_resources(tmp_path, *ARGS, name="")
        assert result.returncode == 1
        assert "::error::Windows reads no name from core/synnax.exe" in result.stdout

    def test_should_require_three_arguments(self, tmp_path: Path) -> None:
        result, calls = set_resources(tmp_path, *ARGS[:2])
        assert result.returncode == 2
        assert calls == []
