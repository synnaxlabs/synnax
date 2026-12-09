#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Sorts the CI jobs that failed since the last sweep and acts on each.

    python3 triage_failures.py --run-id <id> --out <dir> [--dry-run]

It reads the runs that ended between the start of the last successful scheduled sweep
and the start of this one: CI runs in the merge queue, scheduled Nightly runs, and runs
of a push to main. A merge queue run that ends cancelled counts only when a job in it
failed. It sorts each failed job into one category:

- infra: failure_log.py found a fault of the runner, the disk, the memory, the network,
  a package mirror, a registry, a rate limit, or a timeout. When every failed job of a
  run is infra, it reruns the failed jobs one time: only on the first attempt, only
  while the merge group still exists, and only on the newest run of a push or schedule.
- own: a merge queue job that also failed on the newest CI run of the pull request.
- known: a test with an open `flake` issue, an open pull request that names it in its
  title, or a file in `.github/flakes.json`.
- new: all other failures.

It files one issue with the `flake` label for each failed test that is known or new,
and comments on that issue when the test fails again. The issue body holds the test's
key, so a test gets one issue. A job with more than MAX_TESTS failed tests gets no
issues, since one cause such as a lost Core failed them all.

It writes to <out>:

- slack.json, a Slack payload, only when a job is known, new, or infra that it did not
  rerun.
- issues.json, the issues it filed or commented on. This is the hook for agents: the
  shepherd or the dispatcher can take the open `flake` issues from here.
- summary.md, every failure for the step summary.

A failed request for one run does not stop the others, but the script then exits with
status 1, so the next sweep reads the same window again. The issue key keeps a test to
one issue then, but the issue can get a second comment. --dry-run makes no change on
GitHub. Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import argparse
import json
import os
import re
import subprocess
import sys
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any, Literal

from failure_log import FailedTest, Verdict, flaky, read

WORKFLOW = "report.ci-failures.yaml"
SOURCES = (
    "actions/workflows/ci.yaml/runs?event=merge_group",
    "actions/workflows/nightly.yaml/runs?event=schedule",
    "actions/runs?event=push&branch=main",
)
# Workflows of a push to main that are not builds or tests.
IGNORED = ("agent.", "dispatch.", "relay.", "report.", "merge.", "review.", "label.")
GATES = ("OK", "Fail fast", "Wake the shepherd")
FAILED = ("failure", "timed_out")
RUN_FAILED = (*FAILED, "startup_failure")
FIRST_WINDOW = timedelta(minutes=30)
MAX_WINDOW = timedelta(hours=6)
# A run can wait for runners and the groups ahead of it for hours before it ends.
CREATED = timedelta(hours=6)
MAX_TESTS = 5
LABEL = "flake"
MARKER = re.compile(r"<!-- flake-key: (.+?) -->")
MAX_TAIL = 6_000
MAX_SLACK = 3_500
_QUEUE = re.compile(r"^gh-readonly-queue/[^/]+/pr-(\d+)-")

Api = Callable[..., str]
Run = dict[str, Any]
Job = dict[str, Any]
Category = Literal["infra", "own", "known", "new"]


@dataclass(kw_only=True)
class Failure:
    run: Run
    job: Job
    verdict: Verdict
    category: Category
    # None when the failure is the whole job.
    test: FailedTest | None = None
    note: str = ""
    issue: int | None = None

    def what(self) -> str:
        if self.test:
            return self.test.key()
        return self.verdict.reason


@dataclass(kw_only=True)
class Result:
    failures: list[Failure] = field(default_factory=list)
    # The outcome of the rerun of each run that had only infra failures, by run ID.
    reruns: dict[int, str] = field(default_factory=dict)
    # The runs for which a request failed.
    errors: list[int] = field(default_factory=list)


def _time(text: str) -> datetime:
    return datetime.fromisoformat(text.strip())


def _rows(api: Api, path: str, jq: str) -> list[dict[str, Any]]:
    out = api(path, "--paginate", "--jq", f"{jq} | tojson")
    return [json.loads(line) for line in out.split("\n") if line]


def window(api: Api, repo: str, run_id: int) -> tuple[datetime, datetime]:
    """Returns the start of the last successful scheduled sweep and the start of this
    one. The first sweep looks back FIRST_WINDOW, and no sweep looks back past
    MAX_WINDOW. A dispatched sweep moves no window, since it can be a dry run."""
    until = _time(api(f"repos/{repo}/actions/runs/{run_id}", "--jq", ".run_started_at"))
    last = api(
        f"repos/{repo}/actions/workflows/{WORKFLOW}/runs?event=schedule"
        "&status=success&per_page=1",
        *("--jq", ".workflow_runs[0].run_started_at // empty"),
    ).strip()
    since = _time(last) if last else until - FIRST_WINDOW
    return max(since, until - MAX_WINDOW), until


def watched(run: Run, since: datetime, until: datetime) -> bool:
    """Returns True if run ended in the window with a conclusion worth a look."""
    name = run["path"].split("/")[-1]
    return (
        run["status"] == "completed"
        and since <= _time(run["updated_at"]) < until
        and (
            run["conclusion"] in RUN_FAILED
            or (run["event"] == "merge_group" and run["conclusion"] == "cancelled")
        )
        and not name.startswith(IGNORED)
    )


def failed_jobs(run: Run, jobs: list[Job]) -> list[Job]:
    """Returns the jobs of run that failed. A job that reached its timeout ends
    cancelled with a runner. A cancelled job in the merge queue is no failure, since
    Fail fast cancels every job of a run when one fails."""
    out = []
    for job in jobs:
        if job["name"].split(" / ")[-1] in GATES:
            continue
        timed_out = (
            job["conclusion"] == "cancelled"
            and bool(job.get("runner_id"))
            and run["event"] != "merge_group"
            and run["conclusion"] != "cancelled"
        )
        if job["conclusion"] in FAILED or timed_out:
            out.append(job)
    return out


def _stem(test: FailedTest) -> str:
    return test.file.split("/")[-1].split(".")[0]


class Sweep:
    """Holds what one sweep has read, so it reads each item from GitHub one time."""

    def __init__(
        self,
        api: Api,
        repo: str,
        flakes: list[dict[str, Any]],
        dry_run: bool,
    ) -> None:
        self.api = api
        self.repo = repo
        self.flakes = flakes
        self.dry_run = dry_run
        self._pr_failed: dict[int, set[str]] = {}
        self._issues: dict[str, int] | None = None
        self._fix_prs: list[dict[str, Any]] | None = None
        # The keys of the issues this sweep filed, which make no test known.
        self._filed: set[str] = set()
        self.touched: list[dict[str, Any]] = []

    def runs(self, since: datetime, until: datetime) -> list[Run]:
        created = (since - CREATED).strftime("%Y-%m-%dT%H:%M:%SZ")
        jq = (
            ".workflow_runs[] | {id, name, path, event, status, conclusion,"
            " run_attempt, head_branch, head_sha, updated_at, html_url, workflow_id,"
            " display_title}"
        )
        runs = []
        for source in SOURCES:
            path = f"repos/{self.repo}/{source}&created=>={created}&per_page=100"
            runs += [r for r in _rows(self.api, path, jq) if watched(r, since, until)]
        return runs

    def jobs(self, run_id: int) -> list[Job]:
        return _rows(
            self.api,
            f"repos/{self.repo}/actions/runs/{run_id}/jobs?filter=latest&per_page=100",
            ".jobs[] | {id, name, conclusion, runner_id, html_url}",
        )

    def verdict(self, job: Job) -> Verdict:
        try:
            annotations = self.api(
                f"repos/{self.repo}/check-runs/{job['id']}/annotations",
                *("--jq", ".[].message"),
            )
        except subprocess.CalledProcessError:
            annotations = ""
        try:
            log = self.api(
                f"repos/{self.repo}/actions/jobs/{job['id']}/logs",
                "--allow-escape-sequences",
            )
        except subprocess.CalledProcessError:
            # GitHub keeps no log for a job whose runner was lost.
            log = ""
        return read(log, annotations)

    def own(self, run: Run, job: Job) -> int | None:
        """Returns the pull request of a merge queue run when job also failed on the
        newest CI run of the pull request's head."""
        match = _QUEUE.match(run["head_branch"] or "")
        if not match:
            return None
        pr = int(match.group(1))
        if pr not in self._pr_failed:
            sha = self.api(f"repos/{self.repo}/pulls/{pr}", "--jq", ".head.sha")
            newest = self.api(
                f"repos/{self.repo}/actions/workflows/ci.yaml/runs?head_sha="
                f"{sha.strip()}&event=pull_request&per_page=1",
                *("--jq", ".workflow_runs[0].id // empty"),
            ).strip()
            jobs = self.jobs(int(newest)) if newest else []
            self._pr_failed[pr] = {j["name"] for j in jobs if j["conclusion"] in FAILED}
        return pr if job["name"] in self._pr_failed[pr] else None

    def issues(self) -> dict[str, int]:
        """Returns the open flake issues by test key."""
        if self._issues is None:
            rows = _rows(
                self.api,
                f"repos/{self.repo}/issues?labels={LABEL}&state=open&per_page=100",
                ".[] | select(.pull_request | not) | {number, body}",
            )
            self._issues = {
                m.group(1): row["number"]
                for row in rows
                if (m := MARKER.search(row["body"] or ""))
            }
        return self._issues

    def fix_pr(self, test: FailedTest) -> int | None:
        """Returns an open pull request whose title names a flake and the test file."""
        if self._fix_prs is None:
            self._fix_prs = _rows(
                self.api,
                "search/issues?q="
                + f"repo:{self.repo}+is:pr+is:open+in:title+flake&per_page=100",
                ".items[] | {number, title}",
            )
        stem = _stem(test)
        if len(stem) < 4:
            return None
        return next((p["number"] for p in self._fix_prs if stem in p["title"]), None)

    def known(self, test: FailedTest) -> str | None:
        """Returns why test is a known flake, or None."""
        notes = []
        if test.key() in self.issues() and test.key() not in self._filed:
            notes.append(f"issue #{self.issues()[test.key()]}")
        pr = self.fix_pr(test)
        if pr:
            notes.append(f"fix open in #{pr}")
        entry = flaky(test, self.flakes)
        if entry:
            fixes = ", ".join(f"#{n}" for n in entry["fixes"])
            notes.append(f"fixed {len(entry['fixes'])} times before ({fixes})")
        return "; ".join(notes) or None

    def file(self, failure: Failure) -> None:
        """Files an issue for the failed test, or comments on its open issue."""
        assert failure.test
        key = failure.test.key()
        tail = failure.verdict.tail[-MAX_TAIL:]
        where = (
            f"- Job: [{failure.job['name']}]({failure.job['html_url']})\n"
            f"- Run: [{failure.run['name']}: {failure.run['display_title']}]"
            f"({failure.run['html_url']}), `{failure.run['event']}` on "
            f"`{failure.run['head_branch']}`\n"
        )
        log = f"<details><summary>Log tail</summary>\n\n````text\n{tail}\n````\n\n"
        log += "</details>\n"
        if key in self.issues():
            number = self.issues()[key]
            body = f"Failed again.\n\n{where}\n{log}"
            if not self.dry_run:
                self.api(
                    f"repos/{self.repo}/issues/{number}/comments",
                    *("-X", "POST", "-f", f"body={body}"),
                )
            self.touched.append({"number": number, "key": key, "new": False})
        else:
            known = f"\nKnown before: {failure.note}.\n" if failure.note else ""
            body = (
                f"<!-- flake-key: {key} -->\n`{key}` failed in CI.\n\n{where}{known}\n"
                f"{log}\nTo fix it: reproduce the failure, find the cause, and fix "
                "it there. The CI failure sweep comments here each time the test "
                "fails again.\n"
            )
            number = 0
            if not self.dry_run:
                out = self.api(
                    f"repos/{self.repo}/issues",
                    *("-X", "POST", "-f", f"title=Flaky test: {key}"[:256]),
                    *("-f", f"body={body}", "-f", f"labels[]={LABEL}"),
                    *("--jq", ".number"),
                )
                number = int(out)
            self.issues()[key] = number
            self._filed.add(key)
            self.touched.append({"number": number, "key": key, "new": True})
        failure.issue = number or None

    def rerun(self, run: Run) -> str:
        """Reruns the failed jobs of run if it is safe and returns the outcome."""
        if run["run_attempt"] != 1:
            return "not rerun: it was rerun before"
        if run["event"] == "merge_group":
            try:
                self.api(f"repos/{self.repo}/git/ref/heads/{run['head_branch']}")
            except subprocess.CalledProcessError:
                return "not rerun: the merge group is gone"
        else:
            newest = self.api(
                f"repos/{self.repo}/actions/workflows/{run['workflow_id']}/runs?"
                f"branch={run['head_branch']}&event={run['event']}&per_page=1",
                *("--jq", ".workflow_runs[0].id"),
            ).strip()
            if newest != str(run["id"]):
                return "not rerun: a newer run exists"
        if not self.dry_run:
            path = f"repos/{self.repo}/actions/runs/{run['id']}/rerun-failed-jobs"
            self.api(path, "-X", "POST")
        return "rerun"

    def run(self, run: Run) -> tuple[list[Failure], str | None]:
        """Sorts the failed jobs of run and returns them, with the rerun outcome when
        every failure was infra."""
        if run["conclusion"] == "startup_failure":
            job = {"id": 0, "name": run["name"], "html_url": run["html_url"]}
            verdict = Verdict(
                kind="unknown", reason="startup failure", tests=(), tail=""
            )
            return [Failure(run=run, job=job, verdict=verdict, category="new")], None
        out: list[Failure] = []
        for job in failed_jobs(run, self.jobs(run["id"])):
            verdict = self.verdict(job)
            if verdict.kind == "collateral":
                continue
            if verdict.kind == "infra":
                out.append(Failure(run=run, job=job, verdict=verdict, category="infra"))
                continue
            pr = self.own(run, job)
            if pr:
                note = f"also failed on #{pr}"
                out.append(
                    Failure(
                        run=run, job=job, verdict=verdict, category="own", note=note
                    )
                )
                continue
            if not verdict.tests or len(verdict.tests) > MAX_TESTS:
                note = f"{len(verdict.tests)} tests failed" if verdict.tests else ""
                out.append(
                    Failure(
                        run=run, job=job, verdict=verdict, category="new", note=note
                    )
                )
                continue
            for test in verdict.tests:
                known = self.known(test)
                failure = Failure(
                    run=run,
                    job=job,
                    verdict=verdict,
                    category="known" if known else "new",
                    test=test,
                    note=known or "",
                )
                self.file(failure)
                out.append(failure)
        rerun = None
        if out and all(f.category == "infra" for f in out):
            rerun = self.rerun(run)
        return out, rerun


def sweep(sweeper: Sweep, since: datetime, until: datetime) -> Result:
    """Sorts the runs that ended in the window. A failed request for one run does not
    stop the other runs."""
    result = Result()
    for run in sweeper.runs(since, until):
        try:
            failures, rerun = sweeper.run(run)
        except subprocess.CalledProcessError as e:
            print(f"Run {run['id']}: {e}", file=sys.stderr)
            result.errors.append(run["id"])
            continue
        result.failures += failures
        if rerun:
            result.reruns[run["id"]] = rerun
    return result


def _slack(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def _line(group: list[Failure], result: Result, repo_url: str) -> str:
    """Returns one line for the failures of one test, or of one infra cause."""
    first = group[0]
    jobs = [f"<{first.job['html_url']}|{_slack(first.job['name'])}>"]
    jobs += [f"<{f.job['html_url']}|{i}>" for i, f in enumerate(group[1:], 2)]
    parts = [f"• `{_slack(first.what())}` in {', '.join(jobs)}"]
    if first.category == "infra":
        outcomes = {
            result.reruns.get(f.run["id"], "not rerun: other jobs failed")
            for f in group
        }
        parts += sorted(outcomes)
    if first.note:
        parts.append(_slack(first.note))
    if first.issue:
        parts.append(f"<{repo_url}/issues/{first.issue}|#{first.issue}>")
    return ", ".join(parts)


SECTIONS: tuple[tuple[Category, str], ...] = (
    ("new", "*New*"),
    ("known", "*Known flakes*"),
    ("infra", "*Infra*"),
)


def digest(result: Result, since: datetime, repo_url: str) -> str | None:
    """Returns the Slack text of the sweep, or None when it found nothing a person
    needs to see: no failure, or only failures of their own pull request, or infra
    faults that it reran."""
    shown = [
        f
        for f in result.failures
        if f.category in ("new", "known")
        or (f.category == "infra" and result.reruns.get(f.run["id"]) != "rerun")
    ]
    if not shown:
        return None
    lines = [f"*CI failures since {since:%H:%M} UTC*"]
    for category, title in SECTIONS:
        groups: dict[str, list[Failure]] = {}
        for f in shown:
            if f.category == category:
                groups.setdefault(f.what(), []).append(f)
        if groups:
            lines += [title, *(_line(g, result, repo_url) for g in groups.values())]
    reran = sum(1 for outcome in result.reruns.values() if outcome == "rerun")
    own = len({f.run["id"] for f in result.failures if f.category == "own"})
    if reran or own:
        lines.append(f"Reran {reran} runs for infra faults. Skipped {own} runs that")
        lines[-1] += " failed on their own pull request."
    text = "\n".join(lines)
    if len(text) > MAX_SLACK:
        text = text[:MAX_SLACK].rsplit("\n", 1)[0] + "\n… more in the run summary."
    return text


def summary(result: Result) -> str:
    rows = ["| Category | Job | Failure | Note |", "|---|---|---|---|"]
    for f in result.failures:
        note = f.note or result.reruns.get(f.run["id"], "")
        cell = f.what().replace("|", "\\|")
        rows.append(
            f"| {f.category} | [{f.job['name']}]({f.job['html_url']}) | `{cell}` |"
            f" {note} |"
        )
    return "\n".join(rows) + "\n" if result.failures else "No failed jobs.\n"


def _gh_api(*args: str) -> str:
    return subprocess.run(
        [str(Path(__file__).parent / "gh_api.sh"), *args],
        check=True,
        stdout=subprocess.PIPE,
        text=True,
    ).stdout


def main(argv: list[str]) -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--run-id", type=int, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args(argv[1:])
    repo = os.environ["GITHUB_REPOSITORY"]
    root = Path(__file__).resolve().parents[1]
    flakes = json.loads((root / "flakes.json").read_text())
    since, until = window(_gh_api, repo, args.run_id)
    sweeper = Sweep(_gh_api, repo, flakes, args.dry_run)
    result = sweep(sweeper, since, until)
    args.out.mkdir(parents=True, exist_ok=True)
    text = digest(result, since, f"https://github.com/{repo}")
    if text:
        (args.out / "slack.json").write_text(json.dumps({"text": text}))
    (args.out / "issues.json").write_text(json.dumps(sweeper.touched, indent=2))
    (args.out / "summary.md").write_text(summary(result))
    # The next sweep starts at the last successful one, so it reads these runs again.
    if result.errors:
        sys.exit(1)


if __name__ == "__main__":
    main(sys.argv)
