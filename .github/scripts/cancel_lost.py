#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Cancels a run whose job lost its runner.

    python3 cancel_lost.py <workflows directory>

A runner stops a step that runs past its timeout-minutes. When GitHub loses the runner,
as when a hosted machine stops answering, nothing stops the step. GitHub ends the job
only after about 50 minutes, or 5 to 10 minutes after the job limit. The script reads
the steps of each job in progress. A step that runs GRACE past its limit shows that its
runner is lost, so the script cancels the run of that job. On the first attempt of a
merge group run, it first dispatches Merge - Rerun, as Fail fast does, so the lost
runner does not send the pull request out of the queue.

The limit of a step is the largest timeout-minutes of the steps with its name in the
workflow of the run and the workflows that it calls. A name that one of these steps
uses with no number limit has no limit. The script finds the steps with the workflows
in the directory, then checks each with the workflows at the commit of its run, so a
pull request that raises a limit keeps its run.

It prints one line for each run that it cancels. A failed request exits with status 1.
PyYAML must be installed. Environment: GH_TOKEN, GITHUB_REPOSITORY, and DEFAULT_BRANCH.
"""

import json
import os
import subprocess
import sys
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import yaml

# A runner stops a step at its limit in seconds. The rest covers a slow cancel.
GRACE = timedelta(minutes=5)
LOCAL = "./.github/workflows/"
JOBS = """query($url: URI!) {
  resource(url: $url) { ... on WorkflowRun { checkSuite {
    checkRuns(first: 100, filterBy: {checkType: LATEST, status: IN_PROGRESS}) {
      nodes { name steps(first: 100) { nodes { name status startedAt } } }
    }
  } } }
}"""
WORKFLOWS = """query($owner: String!, $name: String!, $expression: String!) {
  repository(owner: $owner, name: $name) {
    object(expression: $expression) {
      ... on Tree { entries { name object { ... on Blob { text } } } }
    }
  }
}"""

# Calls `gh api` with its arguments and returns the output.
Api = Callable[..., str]
Run = dict[str, Any]
Job = dict[str, Any]


def limits(workflows: dict[str, str], path: str) -> dict[str, int]:
    """Returns the limit in minutes of each step name in the workflow at path and the
    workflows it calls. workflows maps the file name of each workflow to its text."""
    found: dict[str, int | None] = {}
    todo = [Path(path).name]
    done: set[str] = set()
    while todo:
        file = todo.pop()
        if file in done or file not in workflows:
            continue
        done.add(file)
        doc = yaml.safe_load(workflows[file])
        jobs = doc.get("jobs") if isinstance(doc, dict) else None
        for job in (jobs or {}).values():
            uses = job.get("uses")
            if isinstance(uses, str) and uses.startswith(LOCAL):
                todo.append(uses.removeprefix(LOCAL))
            for step in job.get("steps") or []:
                name = step.get("name")
                if not isinstance(name, str) or "${{" in name:
                    continue
                limit = step.get("timeout-minutes")
                if not isinstance(limit, int) or isinstance(limit, bool):
                    found[name] = None
                elif name not in found:
                    found[name] = limit
                elif (old := found[name]) is not None:
                    found[name] = max(old, limit)
    return {name: limit for name, limit in found.items() if limit is not None}


def lost(
    jobs: list[Job], limit: dict[str, int], now: datetime
) -> tuple[str, str, int] | None:
    """Returns the job name, step name, and limit of the first step in progress that
    ran GRACE past its limit, or None."""
    for job in jobs:
        for step in job["steps"]["nodes"]:
            minutes = limit.get(step["name"])
            if step["status"] != "IN_PROGRESS" or minutes is None:
                continue
            started = datetime.fromisoformat(step["startedAt"])
            if now - started > timedelta(minutes=minutes) + GRACE:
                return job["name"], step["name"], minutes
    return None


def _runs(read: Api, repo: str) -> list[Run]:
    out = read(
        f"repos/{repo}/actions/runs?status=in_progress&per_page=100",
        *("--paginate", "--jq", ".workflow_runs[] | tojson"),
    )
    return [json.loads(line) for line in out.split("\n") if line]


def _jobs(read: Api, run: Run) -> list[Job]:
    out = read("graphql", "-f", f"query={JOBS}", "-f", f"url={run['html_url']}")
    suite = json.loads(out)["data"]["resource"]["checkSuite"]
    nodes: list[Job] = suite["checkRuns"]["nodes"]
    return nodes


def _workflows_at(read: Api, repo: str, sha: str) -> dict[str, str]:
    owner, name = repo.split("/")
    out = read(
        "graphql",
        *("-f", f"query={WORKFLOWS}", "-f", f"owner={owner}", "-f", f"name={name}"),
        *("-f", f"expression={sha}:.github/workflows"),
    )
    tree = json.loads(out)["data"]["repository"]["object"] or {}
    return {
        e["name"]: e["object"]["text"]
        for e in tree.get("entries", [])
        if e["object"] and e["object"].get("text") is not None
    }


def _cancel(write: Api, repo: str, branch: str, run: Run) -> None:
    """Cancels run. On the first attempt of a merge group run, it first dispatches
    Merge - Rerun, which reruns the failed jobs once the run completes."""
    if run["event"] == "merge_group" and run["run_attempt"] == 1:
        try:
            write(
                f"repos/{repo}/actions/workflows/merge.rerun.yaml/dispatches",
                *("-X", "POST", "-f", f"ref={branch}"),
                *("-f", f"inputs[run]={run['id']}"),
            )
        except subprocess.CalledProcessError:
            print(f"::warning::Could not start Merge - Rerun for run {run['id']}.")
    write(f"repos/{repo}/actions/runs/{run['id']}/cancel", "-X", "POST")


def sweep(
    read: Api,
    write: Api,
    repo: str,
    branch: str,
    workflows: dict[str, str],
    now: datetime,
) -> tuple[list[str], bool]:
    """Cancels each run in progress with a job that lost its runner. workflows maps
    the file name of each workflow on the default branch to its text. Returns a line
    for each cancelled run, and whether every request went through. Read calls may be
    retried; write calls must not be, because a write that fails can still land."""
    lines: list[str] = []
    ok = True
    for run in _runs(read, repo):
        try:
            jobs = _jobs(read, run)
            if lost(jobs, limits(workflows, run["path"]), now) is None:
                continue
            at = _workflows_at(read, repo, run["head_sha"])
            found = lost(jobs, limits(at, run["path"]), now)
            if found is None:
                continue
            _cancel(write, repo, branch, run)
        except subprocess.CalledProcessError:
            print(f"::error::Could not check or cancel run {run['id']}.")
            ok = False
            continue
        job, step, minutes = found
        lines.append(
            f"Cancelled run {run['id']}: {step} in {job} ran past its {minutes}-minute "
            f"limit, so its runner is lost. {run['html_url']}"
        )
    return lines, ok


def _gh(*args: str, retry: bool) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True
    ).stdout


def main(argv: list[str]) -> None:
    def read(*args: str) -> str:
        return _gh(*args, retry=True)

    def write(*args: str) -> str:
        return _gh(*args, retry=False)

    workflows = {p.name: p.read_text() for p in Path(argv[1]).glob("*.y*ml")}
    lines, ok = sweep(
        read,
        write,
        os.environ["GITHUB_REPOSITORY"],
        os.environ["DEFAULT_BRANCH"],
        workflows,
        datetime.now(UTC),
    )
    for line in lines:
        print(line)
    if not ok:
        sys.exit(1)


if __name__ == "__main__":
    main(sys.argv)
