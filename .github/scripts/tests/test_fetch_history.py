#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import shutil
import subprocess
from base64 import b64encode
from pathlib import Path

from scripts_common import (
    git,
    init_repo,
    read_lines,
    stub_env,
    write_files,
    write_stubs,
)

SCRIPT = Path(__file__).resolve().parents[1] / "fetch_history.sh"

# Logs each fetch and diff, and fails the command that $FAILING names while the fails
# file holds a count above zero. With $COMPLETES set, a failed fetch still leaves a
# complete repository.
GIT = """#!/usr/bin/env bash
if [ "$1" = rev-parse ]; then
    if [ -e "$COMPLETE" ]; then echo false; else echo true; fi
    exit
fi
if [ "$1" = merge-base ]; then
    echo "base-of-$2-$3"
    exit
fi
echo "git $*" >> "$LOG"
echo "$GIT_CONFIG_KEY_0=$GIT_CONFIG_VALUE_0" >> "$HEADERS"
if [[ " $* " != *" $FAILING "* ]]; then exit; fi
fails=$(cat "$FAILS")
if [ "$fails" -gt 0 ]; then
    echo $((fails - 1)) > "$FAILS"
    if [ -n "$COMPLETES" ]; then touch "$COMPLETE"; fi
    exit 1
fi
"""

# Logs its limit and runs the command.
TIMEOUT = """#!/usr/bin/env bash
echo "timeout $1 $2 $3" >> "$LOG"
shift 3
exec "$@"
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""

# Long enough that base64 wraps its output on Linux.
TOKEN = "ghs_" + "a" * 200

LIMIT = "timeout -k 10 120"

FETCH = (
    "git -c http.lowSpeedLimit=1000 -c http.lowSpeedTime=60 fetch --quiet --no-tags "
    "--no-recurse-submodules --filter=blob:none --unshallow origin "
    "+refs/heads/*:refs/remotes/origin/* +refs/tags/*:refs/tags/*"
)

DIFF = "git -C core diff --relative base-of-origin/main-HEAD"


def fetch(
    tmp_path: Path,
    fails: int,
    *args: str,
    completes: bool = False,
    failing: str = "fetch",
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    stubs = {"git": GIT, "sleep": SLEEP, "timeout": TIMEOUT}
    bin_dir = write_stubs(tmp_path / "bin", stubs)
    fails_file = tmp_path / "fails"
    fails_file.write_text(str(fails))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), *args],
        cwd=tmp_path,
        env=stub_env(
            bin_dir,
            LOG=str(log),
            GH_TOKEN=TOKEN,
            HEADERS=str(tmp_path / "headers"),
            FAILS=str(fails_file),
            FAILING=failing,
            COMPLETE=str(tmp_path / "complete"),
            COMPLETES="1" if completes else "",
        ),
        capture_output=True,
        text=True,
    )
    calls = read_lines(log)
    return result, calls


class TestFetchHistory:
    """Tests for fetching the blob-less history with retries."""

    def test_should_fetch_once_when_the_fetch_succeeds(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 0)
        assert result.returncode == 0
        assert calls == [LIMIT, FETCH]

    def test_should_retry_with_a_growing_wait(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 2)
        assert result.returncode == 0
        attempt = [LIMIT, FETCH]
        assert calls == [*attempt, "sleep 15", *attempt, "sleep 30", *attempt]

    def test_should_not_unshallow_a_complete_repository(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 1, completes=True)
        assert result.returncode == 0
        retry = FETCH.replace(" --unshallow", "")
        assert calls == [LIMIT, FETCH, "sleep 15", LIMIT, retry]

    def test_should_fail_after_three_attempts(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 3)
        assert result.returncode == 1
        attempt = [LIMIT, FETCH]
        assert calls == [*attempt, "sleep 15", *attempt, "sleep 30", *attempt]
        assert "::error::git fetch of the history failed 3 times" in result.stdout

    def test_should_read_the_diff_against_a_ref(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 0, "origin/main", "core")
        assert result.returncode == 0
        assert calls == [LIMIT, FETCH, LIMIT, DIFF]

    def test_should_retry_only_the_diff_when_it_fails(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 1, "origin/main", "core", failing="diff")
        assert result.returncode == 0
        assert calls == [LIMIT, FETCH, LIMIT, DIFF, "sleep 15", LIMIT, DIFF]

    def test_should_fail_after_three_failed_diffs(self, tmp_path: Path) -> None:
        result, _ = fetch(tmp_path, 3, "origin/main", "core", failing="diff")
        assert result.returncode == 1
        message = "::error::git diff of core against origin/main failed 3 times"
        assert message in result.stdout

    def test_should_send_the_token_with_each_request(self, tmp_path: Path) -> None:
        result, _ = fetch(tmp_path, 1, "origin/main", "core")
        assert result.returncode == 0
        basic = b64encode(f"x-access-token:{TOKEN}".encode()).decode()
        header = f"http.https://github.com/.extraHeader=AUTHORIZATION: basic {basic}"
        assert read_lines(tmp_path / "headers") == [header] * 3

    def test_should_fail_without_a_token(self, tmp_path: Path) -> None:
        bin_dir = write_stubs(tmp_path / "bin", {"git": "#!/usr/bin/env bash\n"})
        result = subprocess.run(
            [str(SCRIPT)],
            env=stub_env(bin_dir, GH_TOKEN=""),
            capture_output=True,
            text=True,
        )
        assert result.returncode != 0
        assert "GH_TOKEN" in result.stderr

    def test_should_leave_the_diff_of_a_module_readable_without_the_remote(
        self, tmp_path: Path
    ) -> None:
        upstream = write_files(tmp_path / "upstream", {"core/main.go": "old\n"})
        init_repo(upstream)
        git(upstream, "config", "uploadPack.allowFilter", "true")
        git(upstream, "add", ".")
        git(upstream, "commit", "-q", "-m", "base")
        git(upstream, "switch", "-q", "-c", "change")
        write_files(upstream, {"core/main.go": "new\n"})
        git(upstream, "commit", "-q", "-a", "-m", "change")
        url = upstream.as_uri()
        git(tmp_path, "clone", "-q", "--depth", "1", "-b", "change", url, "work")
        bin_dir = write_stubs(tmp_path / "bin", {"timeout": TIMEOUT})
        subprocess.run(
            [str(SCRIPT), "origin/main", "core"],
            cwd=tmp_path / "work",
            env=stub_env(bin_dir, GH_TOKEN=TOKEN, LOG=str(tmp_path / "log")),
            check=True,
        )
        shutil.rmtree(upstream)
        diff = git(tmp_path / "work/core", "diff", "--relative", "origin/main", "--")
        assert "-old\n+new" in diff
