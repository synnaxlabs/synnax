#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the base of the nightly Go benchmarks, and writes the state of the run.

python3 go_bench_base.py <repository> <run id> <head> <state file>

The state of a run holds its base and the count of base failures in a row. The script
reads the state and the bench result of the last scheduled nightly run of this
repository that left a state, and moves the base to that run's head when its bench
compared. When a base build or run fails, the first run keeps the base and a second
run in a row moves it. A run that did not compare keeps the state. The script prints no
base when the head is not ahead of it, and refuses a base that is not a commit SHA.
"""

import io
import json
import re
import subprocess
import sys
import zipfile
from collections.abc import Callable
from dataclasses import asdict, dataclass
from enum import Enum
from pathlib import Path
from typing import Any

Api = Callable[..., bytes]

ARTIFACT = "go-bench-base"
STATE = "state.json"
BENCH = "Go benchmarks / "
WORKFLOW = ".github/workflows/nightly.yaml"
SHA = re.compile(r"[0-9a-f]{40}")
BASE_FAILED = re.compile(r"base (\S+) failed: ")
HEAD_FAILED = re.compile(r"head (\S+) failed: ")


@dataclass(frozen=True)
class State:
    """The base of a run, and the count of runs in a row that a base failure ended."""

    base: str
    failures: int = 0


def sha(value: object) -> str:
    """Returns value when it is a full commit SHA, and raises ValueError otherwise."""
    if not isinstance(value, str) or not SHA.fullmatch(value):
        raise ValueError(f"{value!r} is not a commit SHA")
    return value


class Result(Enum):
    """What the bench of a run did."""

    COMPARED = "compared"
    BROKEN = "broken"
    SKIPPED = "skipped"


def result(
    jobs: dict[str, str], notes: dict[str, list[str]]
) -> tuple[Result, list[str]]:
    """Returns the result of a bench from the conclusion and the annotations of each
    job, and the packages whose base failed."""
    every = [n for ns in notes.values() for n in ns]
    failed = sorted({m[1] for n in every if (m := BASE_FAILED.match(n))})
    bench = jobs.get("Bench")
    if bench in (None, "skipped"):
        return Result.SKIPPED, failed
    if bench != "success" or any(HEAD_FAILED.match(n) for n in every):
        return Result.BROKEN, failed
    confirm = jobs.get("Confirm")
    regressed = any(n.endswith(" regressed") for n in notes.get("Confirm", []))
    if confirm in ("success", "skipped") or (confirm == "failure" and regressed):
        return Result.COMPARED, failed
    return Result.BROKEN, failed


def advance(
    state: State, head: str, res: Result, failed: list[str]
) -> tuple[State, list[str]]:
    """Returns the state after a run on head, and the warnings to post."""
    if res is not Result.COMPARED:
        return state, []
    if not failed:
        return State(head), []
    pkgs = ", ".join(failed)
    if state.failures == 0:
        return State(state.base, 1), [
            f"The base {state.base[:10]} failed for {pkgs}, so the next run keeps it."
        ]
    return State(head), [
        f"The base {state.base[:10]} failed for {pkgs} twice, so it moves to"
        f" {head[:10]}. No run compared {pkgs} from {state.base[:10]} to {head[:10]}."
    ]


def gh(*args: str) -> bytes:
    """Calls the GitHub API with the gh CLI."""
    return subprocess.run(["gh", "api", *args], capture_output=True, check=True).stdout


def trusted(run: dict[str, Any]) -> bool:
    """Returns True if run is a scheduled nightly run of this repository on main."""
    return bool(
        run["event"] == "schedule"
        and run["path"] == WORKFLOW
        and run["head_branch"] == "main"
        and run["head_repository"]["id"] == run["repository"]["id"]
    )


def last_state(api: Api, repo: str, run_id: int) -> tuple[int, str, State] | None:
    """Returns the run, head, and state of the newest earlier scheduled nightly run
    that left a state."""
    found = [
        a
        for line in api(
            "--paginate",
            f"repos/{repo}/actions/artifacts?name={ARTIFACT}&per_page=100",
            "--jq",
            ".artifacts[] | tojson",
        ).splitlines()
        if not (a := json.loads(line))["expired"]
        and a["workflow_run"]["head_repository_id"]
        == a["workflow_run"]["repository_id"]
        and a["workflow_run"]["id"] < run_id
    ]
    for artifact in sorted(found, key=lambda a: a["workflow_run"]["id"], reverse=True):
        run = json.loads(
            api(f"repos/{repo}/actions/runs/{artifact['workflow_run']['id']}")
        )
        if not trusted(run):
            continue
        data = api(f"repos/{repo}/actions/artifacts/{artifact['id']}/zip")
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            raw = json.loads(z.read(STATE))
        state = State(sha(raw["base"]), int(raw.get("failures", 0)))
        return run["id"], sha(run["head_sha"]), state
    return None


def bench(
    api: Api, repo: str, run_id: int
) -> tuple[dict[str, str], dict[str, list[str]]]:
    """Returns the conclusion and the annotations of each bench job of a run."""
    jobs = [
        json.loads(line)
        for line in api(
            "--paginate",
            f"repos/{repo}/actions/runs/{run_id}/jobs?per_page=100",
            "--jq",
            f'.jobs[] | select(.name | startswith("{BENCH}")) | tojson',
        ).splitlines()
    ]
    notes = {
        j["name"].removeprefix(BENCH): [
            str(n["message"])
            for n in json.loads(
                api(f"repos/{repo}/check-runs/{j['id']}/annotations?per_page=100")
            )
        ]
        for j in jobs
        if j["conclusion"] not in (None, "skipped")
    }
    return {j["name"].removeprefix(BENCH): j["conclusion"] for j in jobs}, notes


def base(api: Api, repo: str, run_id: int, head: str) -> tuple[State, list[str]]:
    """Returns the state of this run, and the warnings to post."""
    last = last_state(api, repo, run_id)
    if last is None:
        parent = json.loads(api(f"repos/{repo}/commits/{head}"))["parents"][0]["sha"]
        return State(sha(parent)), []
    last_run, last_head, state = last
    return advance(state, last_head, *result(*bench(api, repo, last_run)))


def main(argv: list[str], api: Api = gh) -> int:
    repo, run_id, head, out = argv
    state, warnings = base(api, repo, int(run_id), head)
    Path(out).write_text(json.dumps(asdict(state)))
    for w in warnings:
        print(f"::warning::{w}", file=sys.stderr)
    status = json.loads(api(f"repos/{repo}/compare/{state.base}...{head}"))["status"]
    print(state.base if status == "ahead" else "")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
