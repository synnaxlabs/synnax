#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Holds a merge group's Ubuntu test bot jobs until the groups ahead of it queued
theirs.

A free self-hosted runner takes the oldest queued job, so without this gate a group
whose build ends first takes the test bots from the groups ahead of it. A group goes on
when it is among the first `slots` groups that wait for checks, or when the nearest
group ahead of it that runs the integration suite queued its test bot jobs or never
will. A group that waits longer than MAX_WAIT_SECONDS goes on, so a slow group ahead
delays it but cannot fail it.

Usage: wait_for_turn.py <head-sha> <slots>. Reads GH_TOKEN and GITHUB_REPOSITORY.
Exits non-zero when the group leaves the merge queue.
"""

import http.client
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

# Must match the job names in ci.yaml and test.integration.yaml. A group ahead can run a
# ci.yaml from before the integration job had a name, so its id names the job there.
CI = "CI"
INTEGRATION = ("Integration", "integration")
GATE = " / Wait for turn"
TEST_BOT_JOBS = " / Test (ubuntu) / "
POLL_SECONDS = 30
MAX_WAIT_SECONDS = 45 * 60
MAX_BACKOFF_SECONDS = 300
REQUEST_TIMEOUT_SECONDS = 30
API = "https://api.github.com"
QUEUE_QUERY = """
query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    mergeQueue(branch: "main") {
      entries(first: 100) { nodes { position state headCommit { oid } } }
    }
  }
}
"""

# Sends a GET, or a POST when given a JSON body, and returns the decoded response.
Request = Callable[[str, dict[str, Any] | None], Any]


class Transient(Exception):
    """A rate limit, server error, or network error that a later poll can retry."""


class Http:
    """Sends authenticated requests to the GitHub API. Raises Transient on a rate
    limit, a server error, or a connection that fails or ends before the full
    response."""

    def __init__(
        self, *, token: str, urlopen: Callable[..., Any] = urllib.request.urlopen
    ) -> None:
        self.token = token
        self.urlopen = urlopen
        self.rest_calls = 0
        self.limits = "remaining= used="

    def _count(self, url: str, headers: Any) -> None:
        if url.startswith(f"{API}/graphql"):
            return
        self.rest_calls += 1
        if headers is not None and headers.get("X-RateLimit-Remaining") is not None:
            left = headers.get("X-RateLimit-Remaining")
            self.limits = f"remaining={left} used={headers.get('X-RateLimit-Used', '')}"

    def report(self) -> None:
        """Prints the REST requests of the job and the last rate limit headers, in the
        form of gh_api.sh."""
        total = self.rest_calls
        if temp := os.environ.get("RUNNER_TEMP"):
            path = os.path.join(temp, "gh_rest_calls")
            with open(path, "a") as f:
                f.write(f"{self.rest_calls}\n")
            with open(path) as f:
                total = sum(int(n) for n in f.read().split())
        print(f"gh-rest: job={total} {self.limits}", file=sys.stderr, flush=True)

    def __call__(self, url: str, body: dict[str, Any] | None) -> Any:
        req = urllib.request.Request(
            url,
            data=json.dumps(body).encode() if body is not None else None,
            headers={
                "Authorization": f"Bearer {self.token}",
                "Accept": "application/vnd.github+json",
            },
        )
        try:
            with self.urlopen(req, timeout=REQUEST_TIMEOUT_SECONDS) as resp:
                self._count(url, getattr(resp, "headers", None))
                return json.load(resp)
        except urllib.error.HTTPError as e:
            self._count(url, e.headers)
            if e.code in (403, 429) and (
                e.headers.get("Retry-After")
                or e.headers.get("X-RateLimit-Remaining") == "0"
            ):
                raise Transient(f"rate limited ({e.code})") from e
            if e.code >= 500:
                raise Transient(f"server error ({e.code})") from e
            raise
        except (OSError, http.client.HTTPException, json.JSONDecodeError) as e:
            raise Transient(f"network error ({e!r})") from e


@dataclass(frozen=True, kw_only=True)
class Entry:
    position: int
    state: str
    sha: str


class GitHub:
    """Reads the merge queue and merge group CI jobs."""

    def __init__(self, *, repository: str, request: Request) -> None:
        self.repository = repository
        self.request = request
        self.run_ids: dict[str, int] = {}
        # The gate job name that a read of all jobs found for a group.
        self.gates: dict[str, str] = {}
        # The groups whose integration suite was skipped, which stays so.
        self.skipped: set[str] = set()

    def queue(self) -> list[Entry]:
        owner, name = self.repository.split("/")
        resp = self.request(
            f"{API}/graphql",
            {"query": QUEUE_QUERY, "variables": {"owner": owner, "name": name}},
        )
        if errors := resp.get("errors"):
            if any(e.get("type") == "RATE_LIMITED" for e in errors):
                raise Transient("GraphQL rate limited")
            raise RuntimeError(f"merge queue query failed: {errors}")
        nodes = resp["data"]["repository"]["mergeQueue"]["entries"]["nodes"]
        return [
            Entry(
                position=n["position"],
                state=n["state"],
                sha=(n["headCommit"] or {}).get("oid", ""),
            )
            for n in nodes
        ]

    def jobs(self, sha: str) -> dict[str, dict[str, Any]]:
        """The jobs of the CI run of the merge group at sha, by name. Empty when the
        run does not exist yet."""
        repo = f"{API}/repos/{self.repository}"
        if sha not in self.run_ids:
            query = urllib.parse.urlencode({"head_sha": sha, "event": "merge_group"})
            runs = self.request(f"{repo}/actions/runs?{query}", None)["workflow_runs"]
            ids = [r["id"] for r in runs if r["name"] == CI]
            if not ids:
                return {}
            self.run_ids[sha] = ids[0]
        jobs: dict[str, dict[str, Any]] = {}
        page = 1
        while True:
            url = (
                f"{repo}/actions/runs/{self.run_ids[sha]}/jobs?per_page=100&page={page}"
            )
            batch = self.request(url, None)["jobs"]
            jobs.update((j["name"], j) for j in batch)
            if len(batch) < 100:
                break
            page += 1
        for name in INTEGRATION:
            if name + GATE in jobs:
                self.gates[sha] = name + GATE
        return jobs

    def gate(self, sha: str) -> dict[str, Any] | None:
        """The latest check run of the gate job of the group at sha, which costs one
        request where the jobs can take two. None when no read of the jobs found the
        gate yet, and an empty dict when its check run does not exist yet."""
        name = self.gates.get(sha)
        if name is None:
            return None
        query = urllib.parse.urlencode({"check_name": name, "filter": "latest"})
        url = f"{API}/repos/{self.repository}/commits/{sha}/check-runs?{query}"
        runs: list[dict[str, Any]] = self.request(url, None)["check_runs"]
        return runs[0] if runs else {}


def _integration(jobs: dict[str, dict[str, Any]], suffix: str = "") -> dict[str, Any]:
    """The job of the integration suite whose name ends in suffix, or an empty dict."""
    return next((jobs[n + suffix] for n in INTEGRATION if n + suffix in jobs), {})


def through(jobs: dict[str, dict[str, Any]]) -> bool:
    """True when a group that runs the integration suite queued its test bot jobs or
    never will. A gate that failed or was cancelled counts, because a failed group
    stays in the queue until GitHub removes it."""
    gate = _integration(jobs, GATE)
    if gate.get("status") != "completed":
        return False
    if gate.get("conclusion") != "success":
        return True
    return any(
        name.startswith(tuple(n + TEST_BOT_JOBS for n in INTEGRATION))
        and job["status"] in ("queued", "in_progress", "completed")
        for name, job in jobs.items()
    )


def ready(github: GitHub, *, sha: str, slots: int) -> bool:
    """True when the group at sha may queue its test bot jobs. A group's path filter
    sees only its own pull request, so a group that skips the integration suite can
    sit between two that run it: the check skips past such groups."""
    waiting = sorted(
        (e for e in github.queue() if e.state == "AWAITING_CHECKS"),
        key=lambda e: e.position,
    )
    shas = [e.sha for e in waiting]
    if sha not in shas:
        raise SystemExit(
            f"merge group {sha} left the queue ({len(shas)} groups waiting)"
        )
    rank = shas.index(sha) + 1
    print(f"{rank} of {len(shas)} groups waiting for checks, {slots} slots", flush=True)
    if rank <= slots:
        return True
    for ahead in reversed(shas[: rank - 1]):
        if ahead in github.skipped:
            continue
        # Only a gate that passed needs the jobs, to find the test bot jobs.
        gate = github.gate(ahead)
        if gate is not None and gate.get("conclusion") != "success":
            return gate.get("status") == "completed"
        jobs = github.jobs(ahead)
        if _integration(jobs).get("status") != "completed":
            return through(jobs)
        github.skipped.add(ahead)
    return True


def wait(
    github: GitHub,
    *,
    sha: str,
    slots: int,
    sleep: Callable[[float], None] = time.sleep,
    clock: Callable[[], float] = time.monotonic,
) -> None:
    """Blocks until the group at sha may queue its test bot jobs, or for at most
    MAX_WAIT_SECONDS."""
    delay: float = POLL_SECONDS
    start = clock()
    while True:
        if clock() - start >= MAX_WAIT_SECONDS:
            print(f"waited {MAX_WAIT_SECONDS // 60} min, going on", flush=True)
            return
        try:
            if ready(github, sha=sha, slots=slots):
                return
            delay = POLL_SECONDS
        except Transient as e:
            delay = min(delay * 2, MAX_BACKOFF_SECONDS)
            print(f"{e}, retrying in {delay:.0f} s", flush=True)
        sleep(delay)


def main() -> None:
    sha, slots = sys.argv[1], int(sys.argv[2])
    http = Http(token=os.environ["GH_TOKEN"])
    github = GitHub(repository=os.environ["GITHUB_REPOSITORY"], request=http)
    try:
        wait(github, sha=sha, slots=max(slots, 1))
    finally:
        http.report()


if __name__ == "__main__":
    main()
