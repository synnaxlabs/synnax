#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reruns the runs of open pull requests that failed only because of a GitHub outage.

    python3 rerun_outage.py <pulls.json>

An outage fails a run in two ways. Jobs get no runner, or the OK job sees needs that
never ran, so no job really fails. Or a job fails because GitHub cut a checkout or
answered a request with a 5xx until the retries of gh_api.sh ran out. The script reruns
such a run one time. It reads the open pull requests from <pulls.json>, a list of
objects with number, headRefOid, and labels. It reruns a run only when all of these are
true:

- Its workflow is in WORKFLOWS, which says why each is safe to run again.
- The run failed on its first attempt, so a run is never rerun two times.
- Each failed job failed because of the outage, or only because another job failed. The
  log of the step that failed decides. A job that timed out, or that got a runner and
  then was cancelled, really failed.
- The outage is over: it failed no such run in the last QUIET, and no request of this
  sweep meets a fault. A rerun during the outage fails again and uses the one rerun. The
  sweep reads these runs anyway, so the signal costs no request, and it comes from the
  same steps that a rerun repeats.
- The pull request is open, its head is still the head of the run, it is not in the
  merge queue, it has no hold label, and a person did not remove it from the queue last.
- For CI, CodeQL, and Check - Classify, the run is the newest of its workflow for the
  head, since a rerun of an older one cancels the newer one.

The merge queue has its own reruns: requeue_stalled.py, pull_unmergeable.py, and
rerun_merge_group.py. Agent - Requeue runs the agent and Sedosaur jobs again.

A failed request for one run does not stop the other runs, unless the run ended in the
last QUIET: the script then exits with status 1 at the end. A GitHub fault that outlasts
the retries of gh_api.sh ends the sweep with only a warning, because the outage goes on
and the next sweep checks the runs again. Environment: GH_TOKEN and
GITHUB_REPOSITORY.
"""

import json
import os
import re
import subprocess
import sys
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from itertools import pairwise
from pathlib import Path
from typing import Any

import gh
from failure_log import clean

HOLD = "hold"
# The exit status of gh_api.sh when a GitHub fault outlasts its retries.
TEMPFAIL = 75


@dataclass(frozen=True, kw_only=True)
class Workflow:
    # The event of the runs that belong to one pull request.
    event: str
    # A newer run of the pull request does the same work, so only the newest counts.
    newest: bool = True
    # A run cancels the run of the same pull request that is in progress.
    cancels: bool = False


# The workflows to rerun. Each reads the pull request live before it acts, or works only
# on the head of its run. The runs of a dispatch name no commit, so their title ends
# with the number of the pull request. Relay - Pull request, Relay - Review, and Relay -
# Review comment do different work for each event, so each of their runs counts.
WORKFLOWS = {
    "ci.yaml": Workflow(event="pull_request", cancels=True),
    "codeql.yaml": Workflow(event="pull_request", cancels=True),
    "check.classify.yaml": Workflow(event="pull_request", cancels=True),
    "relay.pull-request.yaml": Workflow(event="pull_request", newest=False),
    "relay.review.yaml": Workflow(event="pull_request_review", newest=False),
    "relay.review-comment.yaml": Workflow(
        event="pull_request_review_comment", newest=False
    ),
    "check.review.yaml": Workflow(event="workflow_dispatch"),
    "label.classify.yaml": Workflow(event="workflow_dispatch"),
    "merge.auto.yaml": Workflow(event="workflow_dispatch"),
}
DISPATCH = "workflow_dispatch"
_NUMBER = re.compile(r" #(\d+)$")

GATE = "OK"
# Jobs that run only after a check failed, so their failure is no failed check.
NOT_CHECKS = (GATE, "Wake the shepherd")
# The step of the CodeQL gate that fails only because an analysis failed.
NEEDS_STEP = "Fail when an analysis did not finish"
FAILED = ("failure", "timed_out")
# The conclusions of a job that ran, or that its condition or its needs skipped.
ENDED = (*FAILED, "success", "skipped")
# A run can wait for runners for more than an hour before GitHub fails it.
CREATED = timedelta(hours=6)
QUIET = timedelta(minutes=10)

# The steps that an outage can fail, by name. Another failed step is a real failure, so
# its log is not read.
_CHECKOUT_STEP = re.compile(r"Run actions/checkout@|Check ?out ")
_API_STEP = re.compile(
    r"Start |Relay the review$|Report the |Request a review |Rerun the rules check "
    r"|Turn auto-merge on or off$|Find the results$|List the jobs of the run$|Classify$"
)
# These steps start a second review or a second hold when their first dispatch landed.
_NOT_AGAIN = ("Start Review - Sedosaur", "Start Merge - Hold")
_GROUP_RUN = "##[group]Run "
_CHECKOUT = f"{_GROUP_RUN}actions/checkout@"
_GH_ERROR = "##[error]"
_EXIT = f"{_GH_ERROR}Process completed with exit code "
_GIT_ERROR = re.compile(r"##\[error\]|fatal: |error: ")
_GIT_FAULT = re.compile(
    r"unable to access 'https://github\.com/\S+': (?:Failed to connect to github\.com"
    r"|The requested URL returned error: 5\d\d|SSL connection timeout"
    r"|Recv failure: Connection reset by peer|Could not resolve host"
    r"|Operation timed out)"
    r"|error: RPC failed; (?:curl (?!22 )\d+ |HTTP 5\d\d )|has timed out"
)
# The errors that git prints after a download was cut. Alone they prove no outage.
_GIT_AFTER = re.compile(
    r"The process '\S+' failed with exit code \d+"
    r"|could not fetch [0-9a-f]+ from promisor remote|early EOF"
    r"|fetch-pack: invalid index-pack output|\d+ bytes of body are still expected"
    r"|expected flush after ref listing|expected 'packfile'"
    r"|protocol error: bad pack header"
)
# The last line of a step that a request of gh_api.sh failed. A script can end with
# another exit code, and a Python script prints the exit status of gh_api.sh.
_API_FAULT = re.compile(
    rf"^gh: .*\bHTTP 5\d\d\b|returned non-zero exit status {TEMPFAIL}\.$"
)
# gh_api.sh prints its count of requests after each call.
_COUNT = "gh-rest: "

RUNS_QUERY = """query($ids: [ID!]!) {
  nodes(ids: $ids) { ... on WorkflowRun {
    databaseId
    checkSuite {
      checkRuns(first: 10, filterBy: {conclusions: [FAILURE, TIMED_OUT]}) {
        nodes { name conclusion steps(first: 50) { nodes { name conclusion } } }
      }
    }
  } }
}"""
BATCH = 50
PULL_FIELDS = """state headRefOid isInMergeQueue
  labels(first: 100) { nodes { name } }
  timelineItems(last: 1, itemTypes: [REMOVED_FROM_MERGE_QUEUE_EVENT,
    ADDED_TO_MERGE_QUEUE_EVENT]) {
    nodes { ... on RemovedFromMergeQueueEvent { reason actor { __typename } } }
  }"""

Api = Callable[..., str]
Run = dict[str, Any]
Job = dict[str, Any]


def _path(run: Run) -> str:
    return str(run["path"]).rsplit("/", 1)[-1].split("@")[0]


def _ended(run: Run) -> datetime:
    return datetime.fromisoformat(run["updated_at"])


def _failed(job: Job) -> bool:
    # A job that no runner takes also ends as cancelled, but it has no runner.
    return job["conclusion"] in FAILED or (
        job["conclusion"] == "cancelled" and bool(job["runner_id"])
    )


def _no_runner(job: Job) -> bool:
    return job["conclusion"] in (None, "cancelled") and not job["runner_id"]


def _failed_step(job: Job) -> str | None:
    """Returns the name of the only step of job that failed, or None."""
    names = [s["name"] for s in job["steps"] if s["conclusion"] in FAILED]
    return names[0] if len(names) == 1 else None


def _follows(job: Job) -> bool:
    """Returns True if job failed only because another job failed."""
    return job["name"] == GATE or _failed_step(job) == NEEDS_STEP


def _can_be_fault(job: Job) -> bool:
    """Returns True if an outage can fail the step of job that failed."""
    step = _failed_step(job)
    return (
        job["conclusion"] == "failure"
        and step is not None
        and step not in _NOT_AGAIN
        and bool(_CHECKOUT_STEP.match(step) or _API_STEP.match(step))
    )


def fault(step: str, log: str) -> bool:
    """Returns True if the log of a job shows that a GitHub fault failed step."""
    lines = clean(log)
    starts = [i for i, line in enumerate(lines) if line.startswith(_GROUP_RUN)]
    blocks = [lines[i:j] for i, j in pairwise([*starts, len(lines)])]
    if _CHECKOUT_STEP.match(step):
        errors = [
            [line for line in b if _GIT_ERROR.match(line)]
            for b in blocks
            if b[0].startswith(_CHECKOUT) and any(x.startswith(_GH_ERROR) for x in b)
        ]
        # A checkout can have more tries, and the last one failed the job.
        return (
            bool(errors)
            and any(_GIT_FAULT.search(e) for e in errors[-1])
            and all(_GIT_FAULT.search(e) or _GIT_AFTER.search(e) for e in errors[-1])
        )
    for block in reversed(blocks):
        end = next((i for i, x in enumerate(block) if x.startswith(_EXIT)), None)
        if end is None:
            continue
        out = [x for x in block[:end] if x.strip() and not x.startswith(_COUNT)]
        # A step that also logs its own error failed for that error.
        return not any(x.startswith(_GH_ERROR) for x in out) and (
            block[end] == f"{_EXIT}{TEMPFAIL}." or bool(_API_FAULT.search(out[-1]))
        )
    return False


def outage(run: Run, jobs: list[Job], log: Callable[[Job], str]) -> bool:
    """Returns True if run failed on its first attempt and only an outage failed it. The
    log argument returns the log of a job."""
    if (run["status"], run["conclusion"], run["run_attempt"]) != (
        "completed",
        "failure",
        1,
    ):
        return False
    failed = [j for j in jobs if _failed(j) and not _follows(j)]
    checks = [j for j in failed if j["name"] not in NOT_CHECKS]
    if not checks and any(j["name"] == GATE or _no_runner(j) for j in jobs):
        return True
    if not failed or not all(map(_can_be_fault, failed)):
        return False
    return all(fault(_failed_step(j) or "", log(j)) for j in failed)


def candidates(runs: list[Run], pulls: list[dict[str, Any]]) -> list[Run]:
    """Returns the runs worth a look at their jobs, each with the numbers of its open
    pull requests at `pulls`. The runs must be in order from newest to oldest."""
    heads: dict[str, list[int]] = {}
    for pull in pulls:
        heads.setdefault(pull["headRefOid"], []).append(pull["number"])
    numbers = {pull["number"] for pull in pulls}
    held = {pull["number"] for pull in pulls if HOLD in pull["labels"]}
    seen: set[tuple[str, tuple[int, ...]]] = set()
    out: list[Run] = []
    for run in runs:
        path = _path(run)
        workflow = WORKFLOWS.get(path)
        if workflow is None or run["event"] != workflow.event:
            continue
        if workflow.event == DISPATCH:
            match = _NUMBER.search(run["display_title"])
            number = int(match.group(1)) if match else 0
            mine = [number] if number in numbers else []
        else:
            mine = heads.get(run["head_sha"], [])
        if not mine or held.intersection(mine):
            continue
        if workflow.newest and (path, tuple(mine)) in seen:
            continue
        seen.add((path, tuple(mine)))
        if run["run_attempt"] == 1:
            out.append({**run, "pulls": mine})
    return out


def _rows(api: Api, path: str, jq: str) -> list[dict[str, Any]]:
    out = api(path, "--paginate", "--jq", f"{jq} | tojson")
    return [json.loads(line) for line in out.split("\n") if line]


def _without_real(api: Api, runs: list[Run]) -> list[Run]:
    """Returns runs without those in which a job failed at a step that an outage cannot
    fail. One query reads BATCH runs, so a real failure costs no request of its own."""
    real: set[int] = set()
    for i in range(0, len(runs), BATCH):
        ids = [f"ids[]={r['node_id']}" for r in runs[i : i + BATCH]]
        fields = [arg for id in ids for arg in ("-f", id)]
        out = json.loads(api("graphql", "-f", f"query={RUNS_QUERY}", *fields))
        for node in out["data"]["nodes"]:
            suite = (node or {}).get("checkSuite")
            for check in suite["checkRuns"]["nodes"] if suite else []:
                job = {
                    "name": check["name"],
                    "conclusion": check["conclusion"].lower(),
                    "steps": [
                        {
                            "name": s["name"],
                            "conclusion": (s["conclusion"] or "").lower(),
                        }
                        for s in check["steps"]["nodes"]
                    ],
                }
                if not (
                    job["name"] in NOT_CHECKS or _follows(job) or _can_be_fault(job)
                ):
                    real.add(node["databaseId"])
    return [r for r in runs if r["id"] not in real]


def _ready(api: Api, repo: str, runs: list[Run]) -> list[Run]:
    """Returns the runs whose pull requests a rerun can act on."""
    numbers = sorted({n for r in runs for n in r["pulls"]})
    owner, name = repo.split("/")
    fields = " ".join(
        f"p{n}: pullRequest(number: {n}) {{ {PULL_FIELDS} }}" for n in numbers
    )
    query = (
        "query($owner: String!, $name: String!) {"
        f" repository(owner: $owner, name: $name) {{ {fields} }} }}"
    )
    args = ("-f", f"query={query}", "-f", f"owner={owner}", "-f", f"name={name}")
    pulls = json.loads(api("graphql", *args))["data"]["repository"]

    def ready(run: Run, number: int) -> bool:
        pull = pulls[f"p{number}"]
        events = pull["timelineItems"]["nodes"]
        removed = events[0] if events else {}
        return (
            pull["state"] == "OPEN"
            and not pull["isInMergeQueue"]
            and all(label["name"] != HOLD for label in pull["labels"]["nodes"])
            # hold_pulled.sh tells a removal by a person in the same way.
            and not (
                removed.get("reason") == "manual"
                and (removed["actor"] or {}).get("__typename") == "User"
            )
            and (run["event"] == DISPATCH or pull["headRefOid"] == run["head_sha"])
        )

    return [r for r in runs if all(ready(r, n) for n in r["pulls"])]


def _rerun(api: Api, repo: str, run: Run) -> bool:
    """Reruns run and returns True, unless a newer run of its workflow would stop."""
    path = _path(run)
    if WORKFLOWS[path].cancels:
        newest = api(
            f"repos/{repo}/actions/workflows/{path}/runs?head_sha={run['head_sha']}"
            f"&event={run['event']}&per_page=1",
            *("--jq", ".workflow_runs[0].id"),
        )
        if newest.strip() != str(run["id"]):
            return False
    # A rerun of only the failed jobs is not known to start a job that never ran. A
    # relay job that passed must not run again, since it would dispatch again.
    whole = not run["ran"] and (WORKFLOWS[path].cancels or not run["passed"])
    what = "rerun" if whole else "rerun-failed-jobs"
    api(f"repos/{repo}/actions/runs/{run['id']}/{what}", "-X", "POST")
    pulls = ", #".join(map(str, run["pulls"]))
    print(f"Reran {path} run {run['id']} of #{pulls}")
    return True


def sweep(
    api: Api, repo: str, pulls: list[dict[str, Any]], now: datetime
) -> tuple[list[int], list[int]]:
    """Reruns each outage run of pulls once the outage is over. Returns the IDs of the
    runs it reran and the IDs of the runs for which a request failed. A GitHub fault
    that outlasts the retries of gh_api.sh ends the sweep with a warning, and its run is
    in neither list. The api argument calls `gh api` with its arguments and returns the
    output."""
    created = (now - CREATED).strftime("%Y-%m-%dT%H:%M:%SZ")
    failed: list[int] = []
    reran: list[int] = []
    # The jobs whose log the sweep could not read.
    unread: list[int] = []

    def report(run: Run, e: subprocess.CalledProcessError) -> None:
        # A fault shows that the outage goes on, so it ends the sweep.
        if e.returncode == TEMPFAIL:
            raise e
        print(f"run {run['id']}: {e}", file=sys.stderr)
        failed.append(run["id"])

    def stopped(run: Run) -> bool:
        jobs = _rows(
            api,
            f"repos/{repo}/actions/runs/{run['id']}/jobs?per_page=100",
            ".jobs[] | {id, name, conclusion, runner_id,"
            " steps: [.steps[]? | {name, conclusion}]}",
        )
        run["ran"] = all(j["conclusion"] in ENDED for j in jobs) and any(
            _failed(j) and j["name"] != GATE for j in jobs
        )
        run["passed"] = any(j["conclusion"] == "success" for j in jobs)
        return outage(run, jobs, log)

    def log(job: Job) -> str:
        path = f"repos/{repo}/actions/jobs/{job['id']}/logs"
        try:
            return api(path, "--allow-escape-sequences")
        except subprocess.CalledProcessError as e:
            if e.returncode == TEMPFAIL:
                raise
            # GitHub keeps no log for a job whose runner was lost.
            unread.append(job["id"])
            return ""

    try:
        runs = _rows(
            api,
            f"repos/{repo}/actions/runs?status=failure&created=>={created}"
            "&per_page=100",
            ".workflow_runs[] | {id, node_id, path, event, status, conclusion,"
            " run_attempt, head_sha, display_title, updated_at}",
        )
        found = candidates(runs, pulls)
        found = _without_real(api, found) if found else []
        out: list[Run] = []
        # From the last to end, so an outage that goes on stops the reads at once.
        for run in sorted(found, key=_ended, reverse=True):
            unread.clear()
            try:
                stop = stopped(run)
                known = not unread
            except subprocess.CalledProcessError as e:
                report(run, e)
                stop = known = False
            # A run that the sweep could not read can show that the outage goes on.
            if now - _ended(run) < QUIET and (stop or not known):
                print(f"The outage can go on: run {run['id']} failed at {_ended(run)}")
                return reran, failed
            if stop:
                out.append(run)
        ready = _ready(api, repo, out) if out else []
        # From the oldest, so the newest event of a pull request acts last.
        for run in sorted(ready, key=lambda r: r["id"]):
            try:
                if _rerun(api, repo, run):
                    reran.append(run["id"])
            except subprocess.CalledProcessError as e:
                report(run, e)
    except subprocess.CalledProcessError as e:
        if e.returncode != TEMPFAIL:
            raise
        print("::warning::GitHub fault, the next sweep checks the runs again")
    return reran, failed


def main(argv: list[str]) -> None:
    pulls = json.loads(Path(argv[1]).read_text())
    repo = os.environ["GITHUB_REPOSITORY"]
    _, failed = sweep(gh.api, repo, pulls, datetime.now(UTC))
    if failed:
        sys.exit(1)


if __name__ == "__main__":
    main(sys.argv)
