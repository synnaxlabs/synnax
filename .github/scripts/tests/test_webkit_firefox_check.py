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
from typing import Any

import pytest
import yaml
from scripts_common import stub_env, write_stubs

WORKFLOW = Path(__file__).resolve().parents[2] / "workflows" / "test.ts.yaml"
STEP = "Test in WebKit and Firefox"

# Selects the files of the list file whose project matches a --project glob, by the full
# name or the name before " (", as Vitest does. For `pnpm -s test list`, it prints them.
# For a test call, it refuses a shard count above their number, as Vitest does, logs the
# call, its page count, and the files of its shard, marks its browser as running until
# the memory loop has taken $<BROWSER>_SAMPLES samples, and exits with
# $<BROWSER>_STATUS, or with 1 for the shard argument $FAILED_SHARD.
PNPM = r"""#!/usr/bin/env -S python3 -I -S
import math, os, re, sys, time
from pathlib import Path

args = sys.argv[1:]
listed = Path(os.environ["LIST_FILE"]).read_text(encoding="utf-8").splitlines()
globs = [args[i + 1] for i, arg in enumerate(args) if arg == "--project"]


def selected(line):
    found = re.match(r"\[([^\]]*)\] ", line)
    if found is None:
        return False
    name = found.group(1)
    return any(
        re.fullmatch(re.escape(g).replace(r"\*", ".*"), n)
        for g in globs
        for n in (name, name.split(" (")[0])
    )


files = sorted(line for line in listed if selected(line))
if args[:3] == ["-s", "test", "list"]:
    print("\n".join(files))
    sys.exit(0)
for arg in args:
    if arg.startswith("--shard="):
        index, count = map(int, arg.removeprefix("--shard=").split("/"))
        if count > len(files):
            print("Error: --shard <count> must be a smaller than count of test files.")
            sys.exit(1)
        size = math.ceil(len(files) / count)
        files = files[size * (index - 1) : size * index]
browser = "FIREFOX" if "*firefox" in globs else "WEBKIT"
shards = [arg for arg in args if arg.startswith("--shard=")]
with open(os.environ["CALL_LOG"], "a", encoding="utf-8") as log:
    log.write(" ".join([browser, *shards]) + "\n")
pages = [arg.partition("=")[2] for arg in args if arg.startswith("--maxWorkers=")]
with open(os.environ["PAGE_LOG"], "a", encoding="utf-8") as log:
    log.write(" ".join([browser, *pages]) + "\n")
with open(os.environ["RUN_LOG"], "a", encoding="utf-8") as log:
    log.writelines(f"{line}\n" for line in files)
state = Path(os.environ["STATE"])
mark = state / browser
mark.touch()
samples = int(os.environ.get(f"{browser}_SAMPLES", "0"))
while len((state / f"{browser}.samples").read_text(encoding="utf-8")) < samples:
    time.sleep(0.01)
mark.unlink()
if os.environ.get("FAILED_SHARD") in shards:
    sys.exit(1)
sys.exit(int(os.environ.get(f"{browser}_STATUS", "0")))
"""

# Finds a WebKit page while WebKit runs, and while Firefox runs when LINGER is set.
PGREP = """#!/usr/bin/env bash
if [[ -e $STATE/WEBKIT || ( -n ${LINGER:-} && -e $STATE/FIREFOX ) ]]; then
  echo 4242
  exit 0
fi
exit 1
"""

PS = """#!/usr/bin/env bash
echo " 812345 /ms-playwright/webkit/minibrowser-wpe/WPEWebProcess 7 11"
"""

FREE = """#!/usr/bin/env bash
echo "               total        used        free      shared  buff/cache   available"
echo "Mem:           15990        3000         500          10        5000         900"
echo "Swap:              0           0           0"
"""

# Prints the number of CPUs: $CPUS, or 4.
NODE = """#!/usr/bin/env bash
echo "${CPUS:-4}"
"""

# Counts a whole memory sample for each browser that runs, as the loop sleeps only after
# it logs the sample. Takes the samples every 0.01 s instead of every 5 s.
SLEEP = """#!/usr/bin/env bash
for browser in WEBKIT FIREFOX; do
  if [[ -e $STATE/$browser ]]; then printf . >> "$STATE/$browser.samples"; fi
done
exec /bin/sleep 0.01
"""

# A clock that moves one second at each call, so each sample has its own time. The
# memory loop and the step both read it, so a rename swaps the file whole.
DATE = """#!/usr/bin/env bash
read -r now < "$STATE/clock"
echo $((now + 1)) > "$STATE/clock.$$"
mv "$STATE/clock.$$" "$STATE/clock"
printf '2026-01-01T%06dZ\\n' $((now + 1))
"""

STUBS = {
    "pnpm": PNPM,
    "pgrep": PGREP,
    "ps": PS,
    "free": FREE,
    "node": NODE,
    "sleep": SLEEP,
    "date": DATE,
}


def step_script() -> str:
    workflow: dict[str, Any] = yaml.safe_load(WORKFLOW.read_text(encoding="utf-8"))
    for job in workflow["jobs"].values():
        for step in job.get("steps", []):
            if step.get("name") == STEP:
                script: str = step["run"]
                return script
    raise AssertionError(f"{WORKFLOW} has no step named {STEP}")


def files(project: str, count: int) -> list[str]:
    return [f"[{project}] src/f{i}.spec.ts" for i in range(count)]


class Harness:
    """Runs the step script with stub pnpm, node, pgrep, ps, free, sleep, and date."""

    def __init__(self, path: Path) -> None:
        bin_dir = write_stubs(path / "bin", STUBS)
        (path / "state").mkdir()
        (path / "state" / "WEBKIT.samples").touch()
        (path / "state" / "FIREFOX.samples").touch()
        (path / "state" / "clock").write_text("0\n", encoding="utf-8")
        self.script = path / "step.sh"
        self.script.write_text(step_script(), encoding="utf-8")
        self.list_file = path / "list.txt"
        self.run_log = path / "runs.log"
        self.call_log = path / "calls.log"
        self.page_log = path / "pages.log"
        self.env = stub_env(
            bin_dir,
            RUNNER_OS="Linux",
            RUNNER_TEMP=str(path),
            DIRECTORY=str(path),
            PACKAGE="client",
            PAGE_FILES="0",
            SHARD="1",
            SHARDS="1",
            SPECS="",
            LIST_FILE=str(self.list_file),
            RUN_LOG=str(self.run_log),
            CALL_LOG=str(self.call_log),
            PAGE_LOG=str(self.page_log),
            STATE=str(path / "state"),
        )

    def run(self, listed: list[str], **env: str) -> subprocess.CompletedProcess[str]:
        self.list_file.write_text("\n".join(listed) + "\n", encoding="utf-8")
        return subprocess.run(
            ["bash", "--noprofile", "--norc", "-eo", "pipefail", str(self.script)],
            env={**self.env, **env},
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )

    def ran(self) -> list[str]:
        return _lines(self.run_log)

    def calls(self) -> list[str]:
        return _lines(self.call_log)

    def pages(self) -> list[str]:
        return _lines(self.page_log)


def _lines(path: Path) -> list[str]:
    if not path.exists():
        return []
    return path.read_text(encoding="utf-8").splitlines()


@pytest.mark.parametrize(("shards", "firefox"), [(1, 4), (3, 3), (3, 2), (2, 1)])
def test_runs_each_file_once_across_the_shards(
    tmp_path: Path, shards: int, firefox: int
) -> None:
    """Should run each WebKit and Firefox file once across the shards, however few
    Firefox files there are"""
    harness = Harness(tmp_path)
    listed = files("webkit", 10) + files("firefox", firefox)
    for shard in range(1, shards + 1):
        result = harness.run(listed, SHARDS=str(shards), SHARD=str(shard))
        assert result.returncode == 0, result.stdout + result.stderr
    assert sorted(harness.ran()) == sorted(listed)


@pytest.mark.parametrize(
    ("shards", "webkit", "calls"),
    [
        (3, 2, [["WEBKIT --shard=1/2"], ["WEBKIT --shard=2/2"], []]),
        (
            3,
            191,
            [["WEBKIT --shard=1/3"], ["WEBKIT --shard=2/3"], ["WEBKIT --shard=3/3"]],
        ),
        (3, 1, [["WEBKIT"], [], []]),
    ],
)
def test_runs_webkit_once_a_shard_in_no_more_shards_than_files(
    tmp_path: Path, shards: int, webkit: int, calls: list[list[str]]
) -> None:
    """Should run each WebKit file once in one run a shard, with no WebKit call on a
    shard past the files"""
    harness = Harness(tmp_path)
    listed = files("webkit", webkit)
    for shard, expected in enumerate(calls, start=1):
        made = len(harness.calls())
        result = harness.run(listed, SHARDS=str(shards), SHARD=str(shard))
        assert result.returncode == 0, result.stdout + result.stderr
        assert harness.calls()[made:] == expected
    assert sorted(harness.ran()) == sorted(listed)


def test_splits_webkit_by_the_files_of_a_page(tmp_path: Path) -> None:
    """Should start enough WebKit runs on each shard that a page runs about as many
    files as the limit, and run each file once"""
    harness = Harness(tmp_path)
    listed = files("webkit", 90)
    for shard in (1, 2):
        result = harness.run(listed, SHARDS="2", SHARD=str(shard), PAGE_FILES="20")
        assert result.returncode == 0, result.stdout + result.stderr
    assert harness.calls() == [
        "WEBKIT --shard=1/4",
        "WEBKIT --shard=2/4",
        "WEBKIT --shard=3/4",
        "WEBKIT --shard=4/4",
    ]
    assert sorted(harness.ran()) == sorted(listed)


def test_splits_webkit_into_no_more_runs_than_files(tmp_path: Path) -> None:
    """Should make no WebKit run without a file, and fail when one run fails, even when
    the next run then passes"""
    harness = Harness(tmp_path)
    listed = files("webkit", 3)
    for shard, status in ((1, 1), (2, 0)):
        result = harness.run(
            listed,
            SHARDS="2",
            SHARD=str(shard),
            CPUS="2",
            PAGE_FILES="1",
            FAILED_SHARD="--shard=1/3",
        )
        assert result.returncode == status, result.stdout + result.stderr
    assert harness.calls() == [
        "WEBKIT --shard=1/3",
        "WEBKIT --shard=2/3",
        "WEBKIT --shard=3/3",
    ]


def test_runs_each_project_name_form(tmp_path: Path) -> None:
    """Should run the files of each WebKit and Firefox project name form that Vitest
    prints"""
    harness = Harness(tmp_path)
    browsers = (
        files("desktop-webkit", 3)
        + files("webkit (webkit)", 2)
        + files("firefox (firefox)", 4)
    )
    result = harness.run(browsers + files("chromium", 2))
    assert result.returncode == 0, result.stdout + result.stderr
    assert sorted(harness.ran()) == sorted(browsers)


def test_runs_no_firefox_for_a_package_with_no_firefox_project(
    tmp_path: Path,
) -> None:
    """Should run only WebKit for a package with no Firefox project"""
    harness = Harness(tmp_path)
    result = harness.run(files("webkit", 4))
    assert result.returncode == 0, result.stdout + result.stderr
    assert sorted(harness.ran()) == sorted(files("webkit", 4))
    assert "Firefox ran" not in result.stdout


def test_fails_when_webkit_fails_and_firefox_passes(tmp_path: Path) -> None:
    """Should fail the step when WebKit fails, even when Firefox then passes"""
    harness = Harness(tmp_path)
    listed = files("webkit", 4) + files("firefox", 4)
    result = harness.run(listed, WEBKIT_STATUS="1")
    assert result.returncode == 1
    assert sorted(harness.ran()) == sorted(listed)


@pytest.mark.parametrize("linger", [True, False])
def test_warns_when_webkit_lives_while_firefox_runs(
    tmp_path: Path, linger: bool
) -> None:
    """Should warn only when a WebKit process lives while Firefox runs"""
    # The WebKit samples come before the Firefox run starts, and the step must leave
    # them out. The first Firefox sample can read the clock before that start.
    env = {"WEBKIT_SAMPLES": "2", "FIREFOX_SAMPLES": "2"}
    if linger:
        env["LINGER"] = "1"
    result = Harness(tmp_path).run(files("webkit", 2) + files("firefox", 2), **env)
    assert result.returncode == 0, result.stdout + result.stderr
    assert "lowest free 500 MB, lowest available 900 MB" in result.stdout
    warned = "::warning::A WebKit process was alive" in result.stdout
    assert warned == linger


@pytest.mark.parametrize("page_files", ["0", ""])
def test_runs_webkit_in_one_run_then_firefox(tmp_path: Path, page_files: str) -> None:
    """Should run 191 WebKit files in one run, then Firefox once, with a limit of 0 or
    with none, as on a dispatch"""
    harness = Harness(tmp_path)
    listed = files("webkit (webkit)", 191) + files("firefox (firefox)", 191)
    result = harness.run(listed, PAGE_FILES=page_files)
    assert result.returncode == 0, result.stdout + result.stderr
    assert harness.calls() == ["WEBKIT", "FIREFOX"]
    assert sorted(harness.ran()) == sorted(listed)


@pytest.mark.parametrize(
    ("cpus", "pages"),
    [
        (2, ["WEBKIT 1", "FIREFOX 1"]),
        (3, ["WEBKIT 2", "FIREFOX 1"]),
        (4, ["WEBKIT 2", "FIREFOX 2"]),
        (8, ["WEBKIT 2", "FIREFOX 2"]),
    ],
)
def test_opens_fewer_pages_with_fewer_cpus(
    tmp_path: Path, cpus: int, pages: list[str]
) -> None:
    """Should open one WebKit page with under 3 CPUs, one Firefox page with under 4,
    and else two"""
    harness = Harness(tmp_path)
    result = harness.run(files("webkit", 2) + files("firefox", 2), CPUS=str(cpus))
    assert result.returncode == 0, result.stdout + result.stderr
    assert harness.pages() == pages


@pytest.mark.parametrize(
    ("listed", "counts"),
    [
        (
            files("webkit", 3) + files("firefox", 3) + files("desktop webkit", 1),
            "7 spec files: 3 with a WebKit label and 3 with a Firefox label",
        ),
        ([], "0 spec files: 0 with a WebKit label and 0 with a Firefox label"),
        (
            files("firefox", 2),
            "2 spec files: 0 with a WebKit label and 2 with a Firefox label",
        ),
    ],
)
def test_fails_with_no_vitest_run_for_a_list_it_cannot_split(
    tmp_path: Path, listed: list[str], counts: str
) -> None:
    """Should fail before any Vitest run when a label misses a listed spec file, or
    when Vitest lists no WebKit spec file"""
    harness = Harness(tmp_path)
    result = harness.run(listed)
    assert result.returncode == 1
    assert f"::error::Vitest listed {counts}" in result.stdout
    assert harness.calls() == []
